package cli

//fugaro:labels image

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	dlKafka = "https://archive.example.com/kafka/kafka_2.13-3.8.0.tgz"
	dlMock  = "https://repo.example.com/mockserver/mockserver-5.15.0.jar"
)

var (
	dlHex256 = strings.Repeat("a", 64)
	dlHex512 = strings.Repeat("b", 128)
)

func TestImageAddDownload(t *testing.T) {
	catalogFixture(t)
	before := configOnDisk(t)
	args := []string{"image", "add", "app", "--dockerfile", "acme/app:.fugaro/app.Dockerfile",
		"--download", dlKafka + "=sha512:" + dlHex512, "--download", dlMock + "=sha256:" + dlHex256}

	out, _, err := execute(t, append(args, "--no-apply", "--dry-run", "--json")...)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var doc imageAddPlanDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := doc.Entry.Downloads; len(got) != 2 || got[0].URL != dlKafka || got[0].SHA512 != dlHex512 || got[1].SHA256 != dlHex256 {
		t.Errorf("the plan's downloads = %+v", got)
	}
	if configOnDisk(t) != before {
		t.Error("the dry run wrote the project config")
	}

	if out, _, err := execute(t, append(args, "--no-apply")...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := configOnDisk(t); !strings.Contains(got, dlKafka) || !strings.Contains(got, dlHex256) {
		t.Errorf("the entry was written without its downloads:\n%s", got)
	}
}

func TestImageAddDownloadRefusesBadValuesBeforeWriting(t *testing.T) {
	catalogFixture(t)
	before := configOnDisk(t)
	for name, dl := range map[string]string{
		"no pin":       dlKafka,
		"unknown alg":  dlKafka + "=md5:" + dlHex256,
		"short sum":    dlKafka + "=sha256:abc",
		"plain http":   strings.Replace(dlKafka, "https", "http", 1) + "=sha256:" + dlHex256,
		"with a query": dlKafka + "?x=1=sha256:" + dlHex256,
	} {
		_, errOut, err := execute(t, "image", "add", "app", "--dockerfile", "acme/app:d", "--download", dl, "--no-apply")
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		if len(errOut) > 400 {
			t.Errorf("%s: refusal is long: %q", name, errOut)
		}
		if configOnDisk(t) != before {
			t.Fatalf("%s: wrote the config", name)
		}
	}
}

func TestImageSetReplacesDownloads(t *testing.T) {
	catalogFixture(t)
	if out, _, err := execute(t, "image", "set", "tools", "--download", dlKafka+"=sha512:"+dlHex512, "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := allowFile(t).ImageCatalog.Entries[1]; len(got.Downloads) != 1 || got.Downloads[0].URL != dlKafka {
		t.Fatalf("tools = %+v", got)
	}
	if out, _, err := execute(t, "image", "set", "tools", "--download", dlMock+"=sha256:"+dlHex256, "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cat := allowFile(t).ImageCatalog
	if got := cat.Entries[1].Downloads; len(got) != 1 || got[0].URL != dlMock {
		t.Errorf("the list was not replaced: %+v", got)
	}
	if len(cat.Entries[0].Downloads) != 0 || cat.Entries[0].Name != "base" {
		t.Errorf("another entry changed: %+v", cat.Entries[0])
	}
	if out, _, err := execute(t, "image", "set", "tools", "--no-downloads", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := allowFile(t).ImageCatalog.Entries[1].Downloads; len(got) != 0 {
		t.Errorf("--no-downloads left %+v", got)
	}
}

func TestImageSetNeedsOneOfTheTwoFlags(t *testing.T) {
	catalogFixture(t)
	for _, args := range [][]string{
		{"image", "set", "tools"},
		{"image", "set", "tools", "--no-downloads", "--download", dlKafka + "=sha512:" + dlHex512},
	} {
		if _, _, err := execute(t, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

func TestImageSetUnknownEntry(t *testing.T) {
	catalogFixture(t)
	before := configOnDisk(t)
	_, errOut, err := execute(t, "image", "set", "nope", "--no-downloads", "--no-apply")
	if err == nil || !strings.Contains(err.Error()+errOut, "fugaro image ls") {
		t.Fatalf("err = %v, stderr = %q, want a refusal naming fugaro image ls", err, errOut)
	}
	if configOnDisk(t) != before {
		t.Error("the config changed")
	}
}

func TestImageSetSeedsFromTheNode(t *testing.T) {
	f := newCloudFixture(t)
	f.budget.DB.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(`{"version":11,
		"image_catalog":{"entries":[{"name":"tools","tags":["node"],"source":{"kind":"inline","inline":"FROM scratch\n"}}]}}`))
	if out, _, err := execute(t, "image", "set", "tools", "--download", dlKafka+"=sha512:"+dlHex512, "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := allowFile(t).ImageCatalog; got == nil || len(got.Entries) != 1 || len(got.Entries[0].Downloads) != 1 {
		t.Errorf("the seeded catalog = %+v", got)
	}
}

func TestImageSetRefusesBadValuesBeforeWriting(t *testing.T) {
	catalogFixture(t)
	before := configOnDisk(t)
	many := []string{}
	for i := 0; i < 33; i++ {
		many = append(many, "--download", fmt.Sprintf("https://example.com/f%d.tgz=sha256:%s", i, dlHex256))
	}
	for name, dl := range map[string][]string{
		"plain http": {"--download", strings.Replace(dlKafka, "https", "http", 1) + "=sha256:" + dlHex256},
		"no pin":     {"--download", dlKafka},
		"upper hex":  {"--download", dlKafka + "=sha256:" + strings.ToUpper(dlHex256)},
		"query":      {"--download", dlKafka + "?x=1=sha256:" + dlHex256},
		"33 entries": many,
	} {
		for _, mode := range [][]string{{"--dry-run"}, {"--no-apply"}} {
			args := append(append([]string{"image", "set", "tools"}, dl...), mode...)
			_, errOut, err := execute(t, args...)
			if err == nil {
				t.Errorf("%s %v: accepted", name, mode)
			}
			if strings.Contains(errOut, dlHex256) || strings.Contains(err.Error(), dlHex256) {
				t.Errorf("%s: the refusal echoes the value", name)
			}
			if configOnDisk(t) != before {
				t.Fatalf("%s %v: wrote the config", name, mode)
			}
		}
	}
}
