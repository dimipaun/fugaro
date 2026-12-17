package gcp

import (
	"fmt"
	"strconv"
	"strings"

	cloudbuild "google.golang.org/api/cloudbuild/v1"

	"github.com/dimipaun/fugaro/internal/config"
)

const (
	// catalogDownloadsStepID is the step that reads or fills the mirror and
	// packs the checked files into catalogDownloadsImage (R2).
	catalogDownloadsStepID = "downloads"
	// catalogDownloadsImage is the name the files reach the entry's build by,
	// as catalogCloneImage does the checkout: an image only this worker holds,
	// mounted with RUN --mount=from=fugaro-downloads (D4070).
	catalogDownloadsImage = "fugaro-downloads"
	// catalogDownloadsWork is the step's own staging directory, outside the
	// checkout (catalogContextRoot) and the clone's (catalogCloneWork).
	catalogDownloadsWork = "/workspace/downloads"
)

// catalogDownloadsScript is the step's whole program, and it reads its inputs
// from the environment alone (DL_COUNT, DL_<i>_URL, _ALG, _SUM, _NAME, BUCKET),
// so a URL is data and never shell. It holds the one credential the step has,
// the build identity's token, in a header file used only by gcs() against
// storage.googleapis.com: the upstream fetch is a curl of its own with no
// header, no netrc and no curlrc (-q), because the identity is the shared
// registry's writer and a token sent to an agent-chosen URL would let it
// poison every catalog image (R2). Every byte that enters the packed directory
// is hashed in place first, copy or upstream, and the hash is of the very file
// that is packed (R4). The header file is removed before docker build, so no
// RUN of the pack can read it.
const catalogDownloadsScript = `set -eu
export LC_ALL=C
work=` + catalogDownloadsWork + `
rm -rf "$work"
install -d -m 0700 "$work" "$work/files"
hdr=$work/auth
trap 'rm -f "$hdr"' EXIT
die() { echo "$*" >&2; exit 1; }
bucket=${BUCKET#gs://}
case "$bucket" in ""|*[!a-z0-9._-]*) die "the runs bucket is not a bucket name" ;; esac
token() {
  resp=$(curl -q --silent --show-error --fail --max-time 30 --header "Metadata-Flavor: Google" \
    "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token") \
    || die "the build identity's access token could not be read from the metadata server"
  tok=$(printf '%s' "$resp" | sed -n 's/.*"access_token" *: *"\([A-Za-z0-9._-]*\)".*/\1/p')
  case "$tok" in ""|*[!A-Za-z0-9._-]*) die "the build identity's access token is not one clean value" ;; esac
  (umask 077 && printf 'Authorization: Bearer %s\n' "$tok" > "$hdr")
  unset tok resp
}
gcs() { token; curl -q --silent --show-error --connect-timeout 30 --header "@$hdr" "$@"; }
nofix() { die "the build identity cannot use the mirror: run fugaro update"; }
expired() { die "the build identity's token was refused: retry the build"; }
sum_of() { "$1sum" "$2" | cut -d' ' -f1; }
i=0
while [ "$i" -lt "$DL_COUNT" ]; do
  u=DL_${i}_URL; a=DL_${i}_ALG; s=DL_${i}_SUM; n=DL_${i}_NAME
  url=${!u}; alg=${!a}; want=${!s}; name=${!n}
  case "$alg" in sha256) len=64 ;; sha512) len=128 ;; *) die "download $i has no sha256 or sha512 pin" ;; esac
  case "$want" in *[!0-9a-f]*) die "the checksum of $url is not hex" ;; esac
  [ "${#want}" = "$len" ] || die "the checksum of $url is not $len hex characters"
  case "$name" in ""|[!A-Za-z0-9]*|*[!A-Za-z0-9._+-]*|Dockerfile) die "the file name of $url is not one the build may place" ;; esac
  dest=$work/files/$name
  obj=mirror%2F$alg%2F$want
  api=https://storage.googleapis.com/storage/v1/b/$bucket/o/$obj
  code=$(gcs --output "$dest" --write-out '%{http_code}' "$api?alt=media") \
    || die "reading the mirror copy of $url failed"
  have=0
  case "$code" in
    200) have=1 ;;
    404) ;;
    401) expired ;;
    403) nofix ;;
    *) die "reading the mirror copy of $url answered $code" ;;
  esac
  if [ "$have" = 1 ] && [ "$(sum_of "$alg" "$dest")" != "$want" ]; then
    echo "the mirror copy of $url does not match its checksum: fetching upstream" >&2
    have=0; stale=1
  else
    stale=0
  fi
  if [ "$have" = 0 ]; then
    rm -f "$dest"
    curl -q --silent --show-error --fail --globoff --location --proto =https --proto-redir =https \
      --connect-timeout 30 --output "$dest" "$url" || die "the download $url failed"
    [ "$(sum_of "$alg" "$dest")" = "$want" ] || die "the download $url does not match its $alg checksum"
    if [ "$stale" = 0 ]; then
      code=$(gcs --output /dev/null --write-out '%{http_code}' --request POST \
        --header "Content-Type: application/octet-stream" --upload-file "$dest" \
        "https://storage.googleapis.com/upload/storage/v1/b/$bucket/o?uploadType=media&ifGenerationMatch=0&name=$obj") \
        || die "writing the mirror copy of $url failed"
      case "$code" in
        200|412) ;;
        401) expired ;;
        403) nofix ;;
        *) die "writing the mirror copy of $url answered $code" ;;
      esac
    fi
  fi
  chmod 0644 "$dest"
  i=$((i + 1))
done
rm -f "$hdr"
printf 'FROM scratch\nCOPY . /\n' > "$work/Dockerfile"
docker build --progress plain --file "$work/Dockerfile" --tag ` + catalogDownloadsImage + ` "$work/files"
`

// catalogDownloadsStep is the request's own step for an entry's downloads
// (R2): not the template's, so no entry without downloads carries it and
// TemplateSalt moves for none. The values reach it as env, and the request
// refuses any download R8 refuses before this is built (checkDownloads), so no
// value holds a character Cloud Build would substitute.
func catalogDownloadsStep(s CatalogBuildSpec) *cloudbuild.BuildStep {
	env := []string{"DOCKER_BUILDKIT=1", "BUCKET=" + s.Bucket, "DL_COUNT=" + strconv.Itoa(len(s.Downloads))}
	for i, d := range s.Downloads {
		alg, sum := "sha256", d.SHA256
		if d.SHA512 != "" {
			alg, sum = "sha512", d.SHA512
		}
		p := "DL_" + strconv.Itoa(i) + "_"
		env = append(env, p+"URL="+d.URL, p+"ALG="+alg, p+"SUM="+sum, p+"NAME="+d.FileName())
	}
	return &cloudbuild.BuildStep{
		Id:         catalogDownloadsStepID,
		Name:       "gcr.io/cloud-builders/docker",
		Entrypoint: "bash",
		Env:        env,
		Args:       []string{"-c", cloudBuildEscape(catalogDownloadsScript)},
	}
}

// checkDownloads refuses a download R8 refuses, by the one rule set the config
// states (config.ValidateCatalog) rather than a second copy of it.
func (s CatalogBuildSpec) checkDownloads() error {
	if len(s.Downloads) == 0 {
		return nil
	}
	c := config.Catalog{Entries: []config.Entry{{
		Name: "x", Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}, Downloads: s.Downloads,
	}}}
	var msgs []string
	for _, p := range config.ValidateCatalog("c", c) {
		if strings.Contains(p.Path, ".downloads") {
			msgs = append(msgs, p.Path[strings.Index(p.Path, ".downloads")+1:]+" "+p.Message)
		}
	}
	if len(msgs) > 0 {
		return fmt.Errorf("the entry's downloads: %s", strings.Join(msgs, "; "))
	}
	return nil
}
