package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// identityOnceService stands in for the credentials service and the forge. Its
// GitHub read mint refuses the ADC token, so every GitHub read asks for the
// alternate.
func identityOnceService(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/github/read-token" {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				_, _ = w.Write([]byte(`{"type":"file","encoding":"base64","content":"eA==","size":1}`))
				return
			}
			_, _ = w.Write([]byte("x"))
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+gcloudTokenFixture {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      "a-fixture-read-token",
			"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			"repository": body["repository"],
		})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestOneMintForManyRepositories(t *testing.T) {
	clearAgentMarkers(t)
	openers := map[string]func(*testing.T, *localcfg.Config) gitprov.Opener{
		"enrolled": func(_ *testing.T, lc *localcfg.Config) gitprov.Opener {
			return enrolledProvider(&cloudEnv{lc: lc})
		},
		"lift": func(t *testing.T, lc *localcfg.Config) gitprov.Opener {
			return liftOpener(t.Context(), rereadEngine(t), lc)
		},
		"service": func(_ *testing.T, lc *localcfg.Config) gitprov.Opener {
			return serviceRepoOpener(lc, OpenProvider, surveyRead, nil)
		},
	}
	for name, opener := range openers {
		for _, kind := range []string{gitprov.KindGitHub, gitprov.KindBitbucket} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				url := identityOnceService(t)
				t.Setenv(providers.EnvGitHubAPIURL, url+"/api")
				prevAPI, prevID := serviceReadGitHubAPIURL, serviceReadIdentity
				t.Cleanup(func() { serviceReadGitHubAPIURL, serviceReadIdentity = prevAPI, prevID })
				serviceReadGitHubAPIURL = url + "/api"
				var mints, alternates atomic.Int32
				serviceReadIdentity = func(context.Context, string, string) (personMint, error) {
					mints.Add(1)
					return personMint{Token: adcTokenFixture, Gcloud: func(context.Context) (string, error) {
						alternates.Add(1)
						return gcloudTokenFixture, nil
					}}, nil
				}

				lc := enrolledLC(map[string]localcfg.Repo{})
				lc.CredentialsService = &localcfg.CredentialsService{URL: url}
				for i := range 8 {
					lc.Repos[fmt.Sprintf("acme/app%d", i)] = localcfg.Repo{Provider: kind, GitHubAppID: reviewHeadAppID}
				}
				open := opener(t, lc)
				var wg sync.WaitGroup
				for repo := range lc.Repos {
					wg.Go(func() {
						p, _, err := open(t.Context(), kind, repo)
						if err == nil {
							_, err = p.(gitprov.ContentsReader).Contents(t.Context(), "fugaro.yaml", strings.Repeat("a", 40))
						}
						if err != nil {
							t.Errorf("%s: %v", repo, err)
						}
					})
				}
				wg.Wait()
				if n := mints.Load(); n != 1 {
					t.Errorf("8 repositories made %d mints, want 1", n)
				}
				want := int32(0)
				if kind == gitprov.KindGitHub {
					want = 1
				}
				if n := alternates.Load(); n != want {
					t.Errorf("8 repositories made %d alternate mints, want %d", n, want)
				}
			})
		}
	}
}

func TestSharedMintMintsTheAlternateOnce(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	old := personMintNow
	personMintNow = func() time.Time { return now }
	t.Cleanup(func() { personMintNow = old })

	mints, alternates := 0, 0
	id := shareMint(func(context.Context) (personMint, error) {
		mints++
		return personMint{Token: personJWTFixture(t, now.Add(time.Hour)), Gcloud: func(context.Context) (string, error) {
			alternates++
			return personJWTFixture(t, now.Add(time.Hour)), nil
		}}, nil
	})
	ask := func(want int) {
		t.Helper()
		for range 3 {
			if _, err := id.present(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := id.alternate(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if mints != want || alternates != want {
			t.Errorf("%d mints and %d alternates, want %d of each", mints, alternates, want)
		}
	}
	ask(1)
	now = now.Add(time.Hour)
	ask(2)
}

func TestSharedMintFailsOnce(t *testing.T) {
	refused := errors.New("the login expired")
	t.Run("the mint", func(t *testing.T) {
		var mints atomic.Int32
		id := shareMint(func(context.Context) (personMint, error) {
			mints.Add(1)
			return personMint{}, refused
		})
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if _, err := id.present(t.Context()); !errors.Is(err, refused) {
					t.Errorf("present: %v, want the mint's own refusal", err)
				}
			})
		}
		wg.Wait()
		if n := mints.Load(); n != 1 {
			t.Errorf("a failed mint was asked %d times, want once", n)
		}
	})
	t.Run("the alternate", func(t *testing.T) {
		alternates := 0
		id := shareMint(func(context.Context) (personMint, error) {
			return personMint{Token: adcTokenFixture, Gcloud: func(context.Context) (string, error) {
				alternates++
				return "", refused
			}}, nil
		})
		for range 3 {
			if _, err := id.alternate(t.Context()); !errors.Is(err, refused) {
				t.Errorf("alternate: %v, want the mint's own refusal", err)
			}
		}
		if alternates != 1 {
			t.Errorf("a failed alternate was asked %d times, want once", alternates)
		}
		if tok, err := id.present(t.Context()); err != nil || tok != adcTokenFixture {
			t.Errorf("present after a failed alternate: %v", err)
		}
	})
	for name, pick := range map[string]func(personTokens) func(context.Context) (string, error){
		"present":   func(id personTokens) func(context.Context) (string, error) { return id.present },
		"alternate": func(id personTokens) func(context.Context) (string, error) { return id.alternate },
	} {
		t.Run("a cancelled "+name+" is not kept", func(t *testing.T) {
			ask := pick(shareMint(func(ctx context.Context) (personMint, error) {
				alternate := func(ctx context.Context) (string, error) { return gcloudTokenFixture, ctx.Err() }
				return personMint{Token: adcTokenFixture, Gcloud: alternate}, ctx.Err()
			}))
			cancelled, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := ask(cancelled); !errors.Is(err, context.Canceled) {
				t.Errorf("cancelled: %v", err)
			}
			if _, err := ask(t.Context()); err != nil {
				t.Errorf("after a cancelled one: %v", err)
			}
		})
	}
}
