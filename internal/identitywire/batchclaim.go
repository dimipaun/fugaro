package identitywire

// The batch half of the identity contract: the job a run's record names, the
// attestation a Batch run's claim carries, and the one question the service asks
// about a VM. It is C1 of docs/batch-run-identity/implementation-plan.md, and
// docs/batch-run-identity/contract-batch-claim.md is the document a reader
// outside this package reads: it says in prose what this file declares.
//
// The credentials service creates the job (docs/design/cloud-batch-launch.md):
// it writes the record NAMING the Cloud Batch job it is about to create, creates
// it, records the job's Google-assigned id, and the run on that job's VM claims
// its identity with the VM's own identity token — the attestation. The reason
// the job's name and not the account's is the tie is F4: every Batch job runs as
// the same job service account, so the account proves the JOB and never the
// execution, and the VM's token is what proves the execution.
//
// **What a Cloud Run launch is.** Nothing here: its claim carries no
// attestation, and its record names no job and no id. Its bodies are byte for
// byte the ones of the release behind, which is what makes the two sides of a
// bridge agree (R18).

import (
	"context"
	"strings"
	"time"
)

// JobName is the full resource name of one Cloud Batch job:
//
//	projects/<project>/locations/<location>/jobs/<job>
//
// It is the platform's own spelling of a job and not a name of this contract's,
// and it is what ties a run's record and a VM together.
type JobName string

// Attestation is the identity token of the VM a Batch run is on, whole, in the
// metadata server's full format (U2, R18): what the run's claim carries beside
// its ticket, and what tells the service which VM is claiming.
//
// The full format is the whole point of the read and not a detail of it (U2):
// the token's SIGNED claims carry the instance's id, name, project and zone
// (D3101), and those claims are what the link to the job rests on — the read of
// the instance's own object is the link's cross-check and never its anchor,
// because a launcher and a hand-made VM can write every one of its fields
// (Check 830, U1). The value is a credential of the VM, so it is treated as a
// secret everywhere: it reaches no log line, no error, no audit line and no
// record, exactly as the ticket does (R7).
//
// It is empty for a Cloud Run launch, whose claim is the body it always was.
type Attestation string

// WellFormed reports whether the value is shaped like a token at all: three
// non-empty dot-separated segments of base64url's own characters, which is what
// the metadata server's identity token is.
//
// It is a SPELLING check and not a proof — whether the token is Google's, which
// VM it names, and which job that VM belongs to are the link's (VMIdentity) and
// no parse decides any of them — and it is what lets a claim carrying something
// that is no token be refused without asking a read about it.
func (a Attestation) WellFormed() bool {
	parts := strings.Split(string(a), ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for i := range len(part) {
			switch c := part[i]; {
			case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			default:
				return false
			}
		}
	}
	return true
}

// NamesAJob reports whether this record is a Batch launch's: the service named
// the job it was about to create, and the record carries that name (R1, D3114). A record that names none is a Cloud Run run's, and its
// claim is the claim of the release behind.
func (r Record) NamesAJob() bool { return r.Job != "" }

// The bound a registered job's creation is held to (R1): the job must have been
// created within it of the record's own write, and a job outside it is no job
// this record's ticket was for.
const (
	// ClaimBound is the longest the service may take between the record's write
	// and the create. It is short on purpose — the window between the two is one
	// API call — and it is well inside the
	// ticket's life, which is what keeps the bound the narrower of the two.
	ClaimBound = 15 * time.Minute
	// ClaimClockTolerance is the slack either side of the window, because the
	// record's own time is this service's clock and the creation time is the
	// platform's: two clocks that agree to the second is a promise neither side
	// makes, and a claim refused for a few seconds of skew would be a run nobody
	// could debug.
	ClaimClockTolerance = 2 * time.Minute
)

// VMIdentity answers the one question the claim cannot answer itself (R1,
// D3114): is the VM that presented this attestation a VM of the Batch job the
// record names, and is that job live and created within the bound?
//
// It is the claim's side of what the release wire's JobLink asked (internal/
// credsvc's release wire, which BR23 retired): the same question, asked before
// a run's identity is signed rather than before a seal key was released, and
// answered from the same fact (Check 830, U1, R4).
//
// **What the link rests on is the identity token's signed claims, and the read
// of the instance is a cross-check on them** (U1, U2, O1, D3101; Check 830, as
// the owner settled it on 2026-11-29). The claims carry the instance's id, name,
// project and zone (U2), and THEY say which VM is claiming — never a field of
// the instance's own object, which a launcher and a hand-made VM can both write
// (`u1-handmade` measured a plain Compute Engine VM carrying every one of them).
// The `compute.instances.get` read, of the instance the token names, is that
// cross-check and never the anchor: a forged field on another instance decides
// nothing. How the claims are held to the job is this interface's implementation
// (BR3), and the job's own read is `batch.jobs.get` (D3102 as amended). Until
// the link exists the field that holds it (internal/credsvc's
// IdentityConfig.VMIdentity) is nil, and a record that names a job is served
// nothing.
//
// VMsJob answers false — and no error — for a VM that is no Batch job's, for a
// job that has finished, for a job created outside the bound of recordedAt
// (ClaimClockTolerance included) and for a job whose id is not the registered
// one: those are answers about a caller, and the route answers each of them its
// own refusal. A read that FAILED is the error arm, and an unreadable state is
// not an answer — this service's standing rule, because a run refused for the
// wrong reason is a run nobody can debug.
//
// This interface is declared here and not in internal/credsvc, where the field
// that holds it lives, because that package already declares a VMIdentity of
// its own — the release wire's struct of the caller's own facts — and one name
// in one package is one thing.
type VMIdentity interface {
	// VMsJob reports whether the VM that presented attestation is a VM of job,
	// that job's id is jobID, and that job was live and created within the bound
	// of recordedAt.
	VMsJob(ctx context.Context, attestation Attestation, job JobName, jobID string, recordedAt time.Time) (bool, error)
}
