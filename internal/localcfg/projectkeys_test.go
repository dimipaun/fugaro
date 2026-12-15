package localcfg

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// TestEveryConfigKeyIsClassified is the fence D4101 needs: a key a later task
// adds to Config fails here until ProjectKeys names it. It reads one direction
// only — a row whose field does not exist yet (project_config_generation,
// which M3 adds) is allowed, so the table may land before the field.
func TestEveryConfigKeyIsClassified(t *testing.T) {
	rows := map[string]ConfigKey{}
	for _, row := range ProjectKeys {
		if row.Key == "" {
			t.Fatalf("a row names no key: %+v", row)
		}
		if prev, ok := rows[row.Key]; ok {
			t.Fatalf("%s has two rows: %+v and %+v", row.Key, prev, row)
		}
		switch row.Class {
		case ClassProject, ClassPersonal, ClassDerived:
		default:
			t.Fatalf("%s is %q, which is no class", row.Key, row.Class)
		}
		if strings.TrimSpace(row.Why) == "" {
			t.Fatalf("%s states no reason", row.Key)
		}
		rows[row.Key] = row
	}
	seen := 0
	rt := reflect.TypeOf(Config{})
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if f.PkgPath != "" {
			continue
		}
		key := yamlKeyOf(f)
		if key == "" || key == "-" {
			t.Fatalf("Config field %s is written as no key", f.Name)
		}
		if _, ok := rows[key]; !ok {
			t.Fatalf("Config field %s (key %s) has no row in ProjectKeys: a new key must be classified (D4101)", f.Name, key)
		}
		seen++
	}
	if seen == 0 {
		t.Fatal("no Config field was read; the test proves nothing")
	}
	// The keys D4101 itself names, listed here and not read from the table:
	// the drop test reads the table, so nothing in this file would notice a
	// row moved to ClassProject — and a personal key wrongly called the
	// project's is published to every operator.
	for _, key := range namedPersonal {
		row, ok := rows[key]
		if !ok {
			t.Errorf("%s has no row in ProjectKeys, though D4101 names it", key)
			continue
		}
		if row.Class == ClassProject {
			t.Errorf("%s is ClassProject, though D4101 names it one machine's", key)
		}
	}
}

// namedPersonal are the keys D4101 names as personal or derived, and intake,
// which is never published from its first release (R9): its address is where a
// person's token is sent, so a launcher naming a host of its own there would
// collect the token (F7).
var namedPersonal = []string{
	"user", "commit_name", "commit_email", "endpoints", "bucket_url", "registry",
	"orchestrator_daemon", "update_check", "rigor_pending", "layer_generation",
	"policy_generation", "project_config_generation", "intake",
}

// TestProjectPartDropsPersonalKeys pins that nothing one machine's own reaches
// the document and that no project key is dropped with it (R2, M3's
// TestPersonalKeysNeverLeaveTheMachine).
func TestProjectPartDropsPersonalKeys(t *testing.T) {
	full := &Config{}
	fillConfigValue(reflect.ValueOf(full).Elem())
	part := full.ProjectPart()
	filled := 0
	for _, row := range ProjectKeys {
		f, ok := configField(row.Key)
		if !ok {
			continue // a row whose field a later task adds
		}
		got := reflect.ValueOf(part).Elem().FieldByIndex(f.Index)
		want := reflect.ValueOf(full).Elem().FieldByIndex(f.Index)
		if row.Class == ClassProject {
			wantVal := want.Interface()
			if cs, ok := wantVal.(*CredentialsService); ok {
				// The claim-deploy record is the one per-machine member a
				// project key carries, and ProjectPart strips it (U6); it is
				// asserted below.
				wantVal = withoutRepoClaimDeployRecord(cs)
			}
			if !reflect.DeepEqual(got.Interface(), wantVal) {
				t.Errorf("ProjectPart changed %s, a project key: %v -> %v", row.Key, wantVal, got.Interface())
			}
			continue
		}
		if !got.IsZero() {
			t.Errorf("ProjectPart kept %s, which is %s and is never published: %v", row.Key, row.Class, got.Interface())
		}
		if !want.IsZero() {
			filled++
		}
	}
	if filled == 0 {
		t.Fatal("no personal key could be filled, so the test proves nothing")
	}
	// credentials_service is the project's, and its record of when this
	// machine's own update first found the claim-signing service is not: a
	// published copy would date every teammate's file from one machine's
	// deploy, and release the repository-table drop early (U6).
	if full.CredentialsService == nil || full.CredentialsService.RepoClaimDeployedAt == "" {
		t.Fatal("the test could not fill credentials_service.repo_claim_deployed_at, so nothing was proved")
	}
	cs := part.CredentialsService
	if cs == nil || cs.URL == "" {
		t.Fatalf("ProjectPart dropped credentials_service, which is the project's: %+v", cs)
	}
	if cs.RepoClaimDeployedAt != "" {
		t.Errorf("ProjectPart kept credentials_service.repo_claim_deployed_at, one machine's own record (U6): %q", cs.RepoClaimDeployedAt)
	}
}

// configField is Config's field written as key.
func configField(key string) (reflect.StructField, bool) {
	rt := reflect.TypeOf(Config{})
	for i := 0; i < rt.NumField(); i++ {
		if f := rt.Field(i); f.PkgPath == "" && yamlKeyOf(f) == key {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// fillConfigValue gives every settable field a value, so that a key
// ProjectPart keeps is told apart from one it dropped.
func fillConfigValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.Ptr:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fillConfigValue(v.Elem())
	case reflect.Map:
		v.Set(reflect.MakeMapWithSize(v.Type(), 1))
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillConfigValue(v.Index(0))
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).CanSet() {
				fillConfigValue(v.Field(i))
			}
		}
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(7)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	}
}

// TestNoProjectKeyHoldsASecret is U4's fence: no key published to every
// operator may hold a secret value, only the name of one.
func TestNoProjectKeyHoldsASecret(t *testing.T) {
	fields := configFieldSources(t)
	for _, row := range ProjectKeys {
		if row.Class != ClassProject {
			continue
		}
		src, ok := fields[row.Key]
		if !ok {
			continue
		}
		if m := secretHeldRE.FindString(src.comment); m != "" {
			t.Errorf("%s is the project's but its comment says it holds a secret value (%q); a field that holds one is personal (U4)", row.Key, m)
		}
		if namesASecret(src.name, src.typ) && scalarShape(src.expr) {
			t.Errorf("%s is the project's, its name or type %s names a secret, and its type is a plain scalar: a secret value has no home in a published document (U4)", row.Key, src.typ)
		}
	}
}

// secretHeldRE matches the ways a comment states that the value itself is in
// the field, and not the ways the tree already states the opposite — the
// credentials block's "whose secret value this file never holds", the tokens'
// "each token's value in the service's bundle and nowhere else", the mailbox's
// "the config holds the NAME of the OS keychain item the key lives at". A
// secret named by a key is fine; a secret value held by one is not.
var secretHeldRE = regexp.MustCompile(`(?i)\b(holds?|carries|stores|keeps|contains)\s+(the\s+|a\s+|an\s+|its\s+|this\s+|each\s+|every\s+|their\s+|one\s+)*(secret|token|password|passphrase|credential)s?\b`)

// fieldSource is one Config field as it is written in the source.
type fieldSource struct {
	name    string
	typ     string
	comment string
	expr    ast.Expr
}

// configFieldSources reads Config's fields from the package's own source, which
// is where a field's comment is: reflection holds no comment.
func configFieldSources(t *testing.T) map[string]fieldSource {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "localcfg.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse localcfg.go: %v", err)
	}
	out := map[string]fieldSource{}
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != "Config" {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return true
		}
		found = true
		for _, f := range st.Fields.List {
			if len(f.Names) == 0 || f.Tag == nil {
				continue
			}
			key := yamlTagKey(f.Tag.Value)
			if key == "" {
				continue
			}
			var buf bytes.Buffer
			if err := printer.Fprint(&buf, fset, f.Type); err != nil {
				t.Fatalf("print %s's type: %v", f.Names[0].Name, err)
			}
			comment := ""
			if f.Doc != nil {
				comment = f.Doc.Text()
			}
			out[key] = fieldSource{name: f.Names[0].Name, typ: buf.String(), comment: comment, expr: f.Type}
		}
		return false
	})
	if !found {
		t.Fatal("localcfg.go holds no Config struct; the test proves nothing")
	}
	return out
}

// yamlTagKey is the key a struct tag writes the field as.
func yamlTagKey(tag string) string {
	tag = strings.Trim(tag, "`")
	i := strings.Index(tag, `yaml:"`)
	if i < 0 {
		return ""
	}
	rest := tag[i+len(`yaml:"`):]
	j := strings.Index(rest, `"`)
	if j < 0 {
		return ""
	}
	key, _, _ := strings.Cut(rest[:j], ",")
	return key
}

// namesASecret is whether a field's name or type says it is about a secret.
func namesASecret(name, typ string) bool {
	return secretNameRE.MatchString(name + " " + typ)
}

var secretNameRE = regexp.MustCompile(`(?i)(secret|token|password|passphrase|credential)`)

// scalarShape is whether a type is a string, or a container of one — the shape
// a secret value would be held in. A named type is not: the tree's
// secret-shaped keys hold a record (config.ProjectSecret,
// config.BitbucketToken) whose value lives in a secret store. Nor is a switch:
// `personal_workspace_tokens` names tokens and holds a bool.
func scalarShape(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.StarExpr:
		return scalarShape(x.X)
	case *ast.ArrayType:
		return scalarShape(x.Elt)
	case *ast.MapType:
		return scalarShape(x.Value)
	case *ast.Ident:
		return x.Name == "string" || x.Name == "byte"
	}
	return false
}
