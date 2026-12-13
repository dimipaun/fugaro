package localcfg

import (
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"
)

// retiredRepoSwitchKey is the per-repository record the credentials service's
// switch used to keep: the service is on for every repository now, so a file an
// un-updated machine still holds must load (the entry decode is strict) and
// loses the key on its next write.
const retiredRepoSwitchKey = "credentials_service_ready"

// retiredRepoAccountsKey is the per-repository account list a repository used
// to name: an account's reach is its own allow_data_to now, so the key is
// retired and a file an un-updated machine still holds must load (D3806).
const retiredRepoAccountsKey = "claude_accounts"

// retiredRepoProviderKeysServedKey and retiredRepoStageAccountServedKey are the
// per-repository served facts `fugaro update` used to record (R12, KS19): they
// fed only a per-repository workflow spec no job deploys, so both are retired
// (D3932) and a file an un-updated machine still holds must load (the entry
// decode is strict) and loses the keys on its next write.
const (
	retiredRepoProviderKeysServedKey = "provider_keys_served"
	retiredRepoStageAccountServedKey = "stage_account_served"
)

// foldRetiredRepoSwitch drops retiredRepoSwitchKey from every entry of `repos:`
// before the strict decode.
func foldRetiredRepoSwitch(data []byte) ([]byte, error) {
	return foldRetiredRepoKeys(data, retiredRepoSwitchKey)
}

// foldRetiredRepoAccounts drops retiredRepoAccountsKey from every entry of
// `repos:` before the strict decode (D3806): a repository names no account of
// its own any more, so a file an un-updated machine still holds must load (the
// entry decode is strict) and loses the key on its next write.
func foldRetiredRepoAccounts(data []byte) ([]byte, error) {
	return foldRetiredRepoKeys(data, retiredRepoAccountsKey)
}

// foldRetiredServedFacts drops the two retired served facts from every entry of
// `repos:` before the strict decode (D3932): the per-repository facts feed no
// job, so a file an un-updated machine still holds must load (the entry decode
// is strict) and loses both keys on its next write.
func foldRetiredServedFacts(data []byte) ([]byte, error) {
	return foldRetiredRepoKeys(data, retiredRepoProviderKeysServedKey, retiredRepoStageAccountServedKey)
}

// CountRetiredRepoAccounts is the number of `repos:` entries in data that still
// carry retiredRepoAccountsKey, read before the fold: the fold strips the key
// from the parse, so a parsed config cannot answer, and `fugaro update` counts
// it off the bytes it replaces to say once what it dropped (T9). A document
// that is not the YAML this expects answers 0, the way the fold leaves it for
// the typed decode to report.
func CountRetiredRepoAccounts(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return 0
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return 0
	}
	repos := mappingValue(root.Content[0], "repos")
	if repos == nil || repos.Kind != yaml.MappingNode {
		return 0
	}
	n := 0
	for i := 1; i < len(repos.Content); i += 2 {
		if entry := repos.Content[i]; entry.Kind == yaml.MappingNode && mappingValue(entry, retiredRepoAccountsKey) != nil {
			n++
		}
	}
	return n
}

// foldRetiredRepoKeys drops keys from every entry of `repos:`, the one walk the
// two retired per-repository keys share. A document that is not the YAML this
// expects is returned as it came: the typed decode says so, in its own words.
func foldRetiredRepoKeys(data []byte, keys ...string) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return data, nil // not YAML at all: the typed decode says so, in its own words
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return data, nil
	}
	repos := mappingValue(root.Content[0], "repos")
	if repos == nil || repos.Kind != yaml.MappingNode {
		return data, nil
	}
	dropped := false
	for i := 1; i < len(repos.Content); i += 2 {
		entry := repos.Content[i]
		if entry.Kind != yaml.MappingNode {
			continue
		}
		kept := entry.Content[:0]
		for j := 0; j+1 < len(entry.Content); j += 2 {
			if slices.Contains(keys, entry.Content[j].Value) {
				dropped = true
				continue
			}
			kept = append(kept, entry.Content[j], entry.Content[j+1])
		}
		entry.Content = kept
	}
	if !dropped {
		return data, nil
	}
	out, err := yaml.Marshal(&root)
	if err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	return out, nil
}
