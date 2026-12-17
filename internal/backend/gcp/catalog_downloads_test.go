package gcp

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

const (
	downloadBody = "the archive's bytes\n"
	downloadURL  = "https://archive.example.org/dist/tool-1.2.tgz"
)

func downloadSpec(t *testing.T, ds ...config.Download) CatalogBuildSpec {
	t.Helper()
	s := catalogBuildSpec(t)
	s.Downloads = ds
	return s
}

func sha256Of(b string) string { h := sha256.Sum256([]byte(b)); return hex.EncodeToString(h[:]) }
func sha512Of(b string) string { h := sha512.Sum512([]byte(b)); return hex.EncodeToString(h[:]) }

func requestSteps(t *testing.T, s CatalogBuildSpec) []string {
	t.Helper()
	b, err := CatalogBuildRequest("proj-1234", s)
	if err != nil {
		t.Fatal(err)
	}
	return stepIDs(b)
}

func TestCatalogRequestWithoutDownloadsUnchanged(t *testing.T) {
	want := []string{"prep", credentialStep, catalogDockerfileStepID, catalogCloneStepID, catalogPinStepID,
		"build", "smoke", catalogScanStepID, "promote", catalogTagStepID, catalogRecordStepID, "untag"}
	for _, ds := range [][]config.Download{nil, {}} {
		if got := requestSteps(t, downloadSpec(t, ds...)); !slices.Equal(got, want) {
			t.Fatalf("steps %v, want %v", got, want)
		}
	}
}

func TestDownloadsStepOrder(t *testing.T) {
	got := requestSteps(t, downloadSpec(t, config.Download{URL: downloadURL, SHA256: sha256Of(downloadBody)}))
	at := func(id string) int { return slices.Index(got, id) }
	if at(catalogDownloadsStepID) < 0 || at(catalogDownloadsStepID) <= at(catalogCloneStepID) || at(catalogDownloadsStepID) >= at("build") {
		t.Fatalf("the downloads step is not after the clone and before build: %v", got)
	}
}

// downloadsRig runs the step's own script with stub curl, docker and checksum
// tools, in a directory of its own, so the checks and branches the real step
// takes are the ones exercised. The stubs log each call to a file the test
// reads back.
type downloadsRig struct {
	t      *testing.T
	dir    string
	script string
	env    []string
}

func newDownloadsRig(t *testing.T, d config.Download) *downloadsRig {
	t.Helper()
	dir := t.TempDir()
	st := catalogDownloadsStep(downloadSpec(t, d))
	script := strings.ReplaceAll(strings.ReplaceAll(st.Args[1], "$$", "$"), catalogDownloadsWork, filepath.Join(dir, "work"))
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	stubs := map[string]string{
		"curl": `#!/bin/bash
out=; wo=; hdr=; post=
args=("$@")
url=${args[$# - 1]}
while [ $# -gt 0 ]; do
  case "$1" in
    --output) out=$2; shift ;;
    --write-out) wo=$2; shift ;;
    --header) case "$2" in @*) hdr=$2 ;; esac; shift ;;
    --request) post=$2; shift ;;
  esac
  shift
done
case "$url" in
  *metadata.google.internal*)
    echo META >> "$STUB/log"
    echo '{"access_token":"tok-abc.123","expires_in":3599,"token_type":"Bearer"}'; exit 0 ;;
  https://storage.googleapis.com/upload/*)
    echo "UPLOAD hdr=$hdr post=$post url=$url args=${args[*]}" >> "$STUB/log"
    [ -n "${STUB_UP_DROP:-}" ] && { echo "curl: (56) Recv failure: Connection reset by peer" >&2; exit 56; }
    [ -n "$wo" ] && printf '%s' "${STUB_UP_CODE:-200}"; exit 0 ;;
  https://storage.googleapis.com/*)
    echo "READ hdr=$hdr url=$url args=${args[*]}" >> "$STUB/log"
    [ -n "${STUB_READ_DROP:-}" ] && { echo "curl: (56) Recv failure: Connection reset by peer" >&2; exit 56; }
    if [ -n "${STUB_READ_CODE:-}" ]; then printf '%s' "$STUB_READ_CODE"; exit 0; fi
    if [ -f "$STUB/copy" ]; then cp "$STUB/copy" "$out"; printf 200; else echo '{"error":404}' > "$out"; printf 404; fi
    exit 0 ;;
esac
echo "UPSTREAM hdr=$hdr args=${args[*]}" >> "$STUB/log"
[ -f "$STUB/upstream" ] || exit 22
cp "$STUB/upstream" "$out"
`,
		"docker": "#!/bin/bash\n[ -e \"$STUB/work/auth\" ] && echo TOKEN-FILE-AT-BUILD >> \"$STUB/log\"\necho \"DOCKER $*\" >> \"$STUB/log\"\n",
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"PATH=" + bin + ":/usr/bin:/bin:/sbin", "STUB=" + dir, "HOME=" + dir}
	for _, e := range st.Env {
		if !strings.HasPrefix(e, "DOCKER_BUILDKIT") {
			env = append(env, e)
		}
	}
	return &downloadsRig{t: t, dir: dir, script: script, env: env}
}

func (r *downloadsRig) put(name, body string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *downloadsRig) run(extra ...string) (log, stderr string, err error) {
	r.t.Helper()
	cmd := exec.Command("bash", "-c", r.script)
	cmd.Env = append(slices.Clone(r.env), extra...)
	var eb strings.Builder
	cmd.Stderr = &eb
	_, err = cmd.Output()
	b, _ := os.ReadFile(filepath.Join(r.dir, "log"))
	return string(b), eb.String(), err
}

func TestDownloadsStepRefusesBadCopy(t *testing.T) {
	d := config.Download{URL: downloadURL, SHA256: sha256Of(downloadBody)}

	t.Run("a bad copy is replaced by a checked upstream fetch", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("copy", "tampered\n")
		r.put("upstream", downloadBody)
		log, stderr, err := r.run()
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
		if !strings.Contains(stderr, "does not match its checksum") || strings.Count(stderr, "\n") != 1 {
			t.Fatalf("want one warning line, got %q", stderr)
		}
		if strings.Contains(log, "UPLOAD") || !strings.Contains(log, "UPSTREAM") || !strings.Contains(log, "DOCKER build") {
			t.Fatalf("the bad copy was not bypassed without a write:\n%s", log)
		}
		got, _ := os.ReadFile(filepath.Join(r.dir, "work", "files", "tool-1.2.tgz"))
		if string(got) != downloadBody {
			t.Fatalf("the packed file is %q", got)
		}
	})

	t.Run("a bad copy and a bad upstream pack nothing", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("copy", "tampered\n")
		r.put("upstream", "also tampered\n")
		log, stderr, err := r.run()
		if err == nil || !strings.Contains(stderr, downloadURL) {
			t.Fatalf("want a failure naming the URL, got err=%v stderr=%q", err, stderr)
		}
		if strings.Contains(log, "DOCKER") || strings.Contains(log, "UPLOAD") {
			t.Fatalf("unchecked bytes were packed or written:\n%s", log)
		}
	})

	t.Run("a bad upstream on a miss is never written", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("upstream", "tampered\n")
		log, _, err := r.run()
		if err == nil || strings.Contains(log, "UPLOAD") || strings.Contains(log, "DOCKER") {
			t.Fatalf("err=%v\n%s", err, log)
		}
	})
}

func TestDownloadsStepScript(t *testing.T) {
	d := config.Download{URL: downloadURL, SHA512: sha512Of(downloadBody)}

	t.Run("a hit reads the copy and fetches nothing", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("copy", downloadBody)
		log, stderr, err := r.run()
		if err != nil || strings.Contains(log, "UPSTREAM") || strings.Contains(log, "UPLOAD") {
			t.Fatalf("err=%v %s\n%s", err, stderr, log)
		}
		if !strings.Contains(log, "DOCKER build") || !strings.Contains(log, "--tag "+catalogDownloadsImage) {
			t.Fatalf("no pack into %s:\n%s", catalogDownloadsImage, log)
		}
		if !strings.Contains(log, "mirror%2Fsha512%2F"+d.SHA512) {
			t.Fatalf("the copy is not read by its content address:\n%s", log)
		}
	})

	t.Run("a miss fetches, checks, and creates only if absent", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("upstream", downloadBody)
		log, _, err := r.run()
		if err != nil || !strings.Contains(log, "ifGenerationMatch=0") || !strings.Contains(log, "post=POST") {
			t.Fatalf("err=%v\n%s", err, log)
		}
	})

	t.Run("412 on the create counts as success", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("upstream", downloadBody)
		if log, stderr, err := r.run("STUB_UP_CODE=412"); err != nil || !strings.Contains(log, "DOCKER build") {
			t.Fatalf("err=%v %s\n%s", err, stderr, log)
		}
	})

	t.Run("403 names fugaro update and never falls back to upstream", func(t *testing.T) {
		for _, extra := range []string{"STUB_READ_CODE=403", "STUB_UP_CODE=403"} {
			r := newDownloadsRig(t, d)
			r.put("upstream", downloadBody)
			log, stderr, err := r.run(extra)
			if err == nil || !strings.Contains(stderr, "fugaro update") || strings.Contains(log, "DOCKER") {
				t.Fatalf("%s: err=%v %q\n%s", extra, err, stderr, log)
			}
			if extra == "STUB_READ_CODE=403" && strings.Contains(log, "UPSTREAM") {
				t.Fatalf("fell back to upstream on a 403:\n%s", log)
			}
		}
	})

	t.Run("the token goes to storage alone and upstream is a bare https fetch", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("upstream", downloadBody)
		log, _, err := r.run()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(log, "\n") {
			switch {
			case strings.HasPrefix(l, "READ"), strings.HasPrefix(l, "UPLOAD"):
				if !strings.Contains(l, "hdr=@") {
					t.Errorf("a storage call carries no token header: %s", l)
				}
				if strings.Contains(l, "--location") || strings.Contains(l, "tok-abc") {
					t.Errorf("a storage call follows redirects or has the token in argv: %s", l)
				}
			case strings.HasPrefix(l, "UPSTREAM"):
				if !strings.Contains(l, "hdr= ") || strings.Contains(l, "Authorization") || strings.Contains(l, "tok-abc") {
					t.Errorf("the upstream fetch carries a credential: %s", l)
				}
				for _, f := range []string{"-q ", "--globoff", "--proto =https", "--proto-redir =https"} {
					if !strings.Contains(l, f) {
						t.Errorf("the upstream fetch lacks %q: %s", f, l)
					}
				}
			}
		}
	})

	t.Run("every storage call gets a fresh token", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("upstream", downloadBody)
		log, _, err := r.run()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := strings.Count(log, "META"), strings.Count(log, "READ")+strings.Count(log, "UPLOAD"); got != want || want != 2 {
			t.Fatalf("%d token reads for %d storage calls:\n%s", got, want, log)
		}
	})

	t.Run("401 says the token was refused, not to run update", func(t *testing.T) {
		for _, extra := range []string{"STUB_READ_CODE=401", "STUB_UP_CODE=401"} {
			r := newDownloadsRig(t, d)
			r.put("upstream", downloadBody)
			_, stderr, err := r.run(extra)
			if err == nil || !strings.Contains(stderr, "retry the build") || strings.Contains(stderr, "fugaro update") {
				t.Fatalf("%s: err=%v %q", extra, err, stderr)
			}
		}
	})

	t.Run("the upload streams the checked file", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("upstream", downloadBody)
		log, stderr, err := r.run()
		if err != nil {
			t.Fatalf("%v %s", err, stderr)
		}
		up := ""
		for _, l := range strings.Split(log, "\n") {
			if strings.HasPrefix(l, "UPLOAD") {
				up = l
			}
		}
		dest := filepath.Join(r.dir, "work", "files", "tool-1.2.tgz")
		if !strings.Contains(up, "--upload-file "+dest) || strings.Contains(up, "--data-binary") ||
			!strings.Contains(up, "post=POST") || !strings.Contains(up, "Content-Type: application/octet-stream") {
			t.Fatalf("the upload does not stream the file as a POST of octets: %q", up)
		}
	})

	t.Run("a network drop names the URL", func(t *testing.T) {
		for _, extra := range []string{"STUB_READ_DROP=1", "STUB_UP_DROP=1"} {
			r := newDownloadsRig(t, d)
			r.put("upstream", downloadBody)
			log, stderr, err := r.run(extra)
			if err == nil || strings.Contains(log, "DOCKER") {
				t.Fatalf("%s: err=%v\n%s", extra, err, log)
			}
			named := false
			for _, l := range strings.Split(strings.TrimSpace(stderr), "\n") {
				if strings.Contains(l, downloadURL) && len(l) <= 140 {
					named = true
				}
			}
			if !named {
				t.Fatalf("%s: no line of at most 140 characters names %s: %q", extra, downloadURL, stderr)
			}
		}
	})

	t.Run("the token file is gone before docker build", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("upstream", downloadBody)
		log, stderr, err := r.run()
		if err != nil || !strings.Contains(log, "DOCKER build") {
			t.Fatalf("err=%v %s\n%s", err, stderr, log)
		}
		if strings.Contains(log, "TOKEN-FILE-AT-BUILD") {
			t.Fatalf("docker build ran with the token file present:\n%s", log)
		}
		rendered := catalogDownloadsStep(downloadSpec(t, d)).Args[1]
		if rm, b := strings.Index(rendered, `rm -f "$$hdr"`+"\n"), strings.Index(rendered, "docker build"); rm < 0 || rm > b {
			t.Fatalf("the rendered script does not remove the token file before docker build:\n%s", rendered)
		}
	})

	t.Run("a stale work directory is not reused", func(t *testing.T) {
		r := newDownloadsRig(t, d)
		r.put("copy", downloadBody)
		stale := filepath.Join(r.dir, "work", "files", "old.bin")
		if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stale, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.run(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stale); err == nil {
			t.Fatal("a file of an earlier run was packed")
		}
	})

	t.Run("inputs are env only", func(t *testing.T) {
		st := catalogDownloadsStep(downloadSpec(t, d))
		if strings.Contains(strings.Join(st.Args, ""), "archive.example.org") || strings.Contains(strings.Join(st.Args, ""), d.SHA512) {
			t.Fatal("a URL or checksum is in the step's argv")
		}
		if !slices.Contains(st.Env, "DL_0_URL="+downloadURL) || !slices.Contains(st.Env, "DL_0_SUM="+d.SHA512) {
			t.Fatalf("env %v", st.Env)
		}
		if len(st.Args[1]) >= 10000 {
			t.Fatalf("the script is %d bytes, over Cloud Build's argument limit", len(st.Args[1]))
		}
	})
}

func TestCatalogRequestRefusesBadDownload(t *testing.T) {
	ok := sha256Of(downloadBody)
	for name, ds := range map[string][]config.Download{
		"http":       {{URL: "http://archive.example.org/a.tgz", SHA256: ok}},
		"userinfo":   {{URL: "https://u:p@archive.example.org/a.tgz", SHA256: ok}},
		"query":      {{URL: "https://archive.example.org/a.tgz?x=1", SHA256: ok}},
		"dollar":     {{URL: "https://archive.example.org/$a.tgz", SHA256: ok}},
		"no pin":     {{URL: downloadURL}},
		"short":      {{URL: downloadURL, SHA256: "abc"}},
		"dockerfile": {{URL: "https://archive.example.org/Dockerfile", SHA256: ok}},
		"dup":        {{URL: downloadURL, SHA256: ok}, {URL: "https://other.example.org/tool-1.2.tgz", SHA256: ok}},
	} {
		if _, err := CatalogBuildRequest("proj-1234", downloadSpec(t, ds...)); !errors.Is(err, ErrBadBuildSpec) {
			t.Errorf("%s: err=%v, want ErrBadBuildSpec", name, err)
		}
	}
}
