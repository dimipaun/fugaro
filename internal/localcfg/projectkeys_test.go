package localcfg

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path/filepath"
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
			if mp, ok := wantVal.(map[string]ModelPrice); ok {
				wantVal = withoutCacheSpellings(mp)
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
// operator may hold a secret value, only the name of one. It looks inside the
// package's own struct types too, since a record's field holds a value as well
// as a top-level key does.
func TestNoProjectKeyHoldsASecret(t *testing.T) {
	fields := configFieldSources(t)
	structs := packageStructs(t)
	for _, row := range ProjectKeys {
		if row.Class != ClassProject {
			continue
		}
		src, ok := fields[row.Key]
		if !ok {
			continue
		}
		for path, p := range secretProblems(row.Key, src, structs, "", 0) {
			if _, ok := notSecretValues[path]; !ok {
				t.Error(p)
			}
		}
	}
}

// notSecretValues are nested fields whose name says secret and whose value is
// not one.
var notSecretValues = map[string]string{
	"batch.Secrets":                          "secret resource names, never values (design §1.6)",
	"providers.Secret":                       "the logical name of the secret holding the key, never the key (config/providers.go)",
	"profiles.Secrets":                       "secret names a job profile selects, never values",
	"bitbucket_tokens.ProjectKey":            "a Bitbucket project key shown to operators, never matched",
	"credential_cascade.ConcurrencyPerToken": "a count of runs per shared credential",
	"image_catalog.Entries.Source.Context":   "a build directory; the comment says the checkout carries a credential, the field does not",
	"image_catalog.Entries.Downloads.URL":    "an https URL, whose comment says it carries no credential",
	"budget.FirebaseAPIKey":                  "a web key restricted to Identity Toolkit and Secure Token, public by design",
	"budget.TokenSigner":                     "the signer account's address",
	"mailbox.KeychainItem":                   "the name of an OS keychain item, never its value",
	"workspace_pin.AssertionKey":             "the member-held key assertions are verified against, a pin",
}

// TestSecretCheckCatchesPlantedFields proves the check above can fail: an API
// key field, one worded around the verb, and a token inside a named record.
func TestSecretCheckCatchesPlantedFields(t *testing.T) {
	const planted = `package p
type Up struct {
	Token string
}
type Table map[string]Up
type Cfg struct {
	// Named is a named map of records.
	Named Table ` + "`yaml:\"named\"`" + `
	// Provider is one entry of another package's table.
	Provider other.Prov ` + "`yaml:\"provider\"`" + `
	// OpenAIKey is the API key the runs send to the provider.
	OpenAIKey string ` + "`yaml:\"openai_key\"`" + `
	// Upstream carries the bearer token sent with each call.
	Upstream map[string]Up ` + "`yaml:\"upstream\"`" + `
	// Region is where the installation lives.
	Region string ` + "`yaml:\"region\"`" + `
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", planted, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	structs := map[string]ast.Expr{}
	var cfg *ast.StructType
	for _, d := range file.Decls {
		for _, sp := range d.(*ast.GenDecl).Specs {
			ts := sp.(*ast.TypeSpec)
			structs[ts.Name.Name] = ts.Type
			if ts.Name.Name == "Cfg" {
				cfg = ts.Type.(*ast.StructType)
			}
		}
	}
	foreign, err := parser.ParseFile(fset, "o.go", `package other
type Prov struct {
	// APIKey is the API key the gateway sends.
	APIKey string
	Name   string
}
`, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	structs["other.Prov"] = foreign.Decls[0].(*ast.GenDecl).Specs[0].(*ast.TypeSpec).Type
	got := map[string]int{}
	for _, f := range cfg.Fields.List {
		src := fieldSource{name: f.Names[0].Name, comment: f.Doc.Text(), expr: f.Type, typ: f.Names[0].Name}
		got[f.Names[0].Name] = len(secretProblems(f.Names[0].Name, src, structs, "", 0))
	}
	if got["OpenAIKey"] == 0 || got["Upstream"] == 0 || got["Provider"] == 0 || got["Named"] == 0 {
		t.Errorf("a planted secret field passed the check: %v", got)
	}
	if got["Region"] != 0 {
		t.Errorf("a plain field was flagged: %v", got)
	}
}

// secretProblems is what is wrong with one field published to every operator:
// a comment that says it holds a secret value, or a secret-named plain scalar,
// in the field or in a struct of this package it holds.
func secretProblems(key string, src fieldSource, structs map[string]ast.Expr, pkg string, depth int) map[string]string {
	out := map[string]string{}
	if m := secretHeldRE.FindString(src.comment); m != "" {
		out[key] = (key + " is the project's but its comment says it holds a secret value (" + m + "); a field that holds one is personal (U4)")
	}
	if namesASecret(src.name, src.typ) && scalarShape(src.expr) {
		out[key] = (key + " is the project's, its name or type " + src.typ + " names a secret, and its type is a plain scalar: a secret value has no home in a published document (U4)")
	}
	if depth > 4 {
		return out
	}
	for _, ref := range namedTypes(src.expr, pkg) {
		te, ok := structs[ref.key]
		if !ok {
			continue
		}
		st, ok := te.(*ast.StructType)
		if !ok {
			for k, v := range secretProblems(key, fieldSource{name: src.name, typ: src.typ, expr: te}, structs, ref.pkg, depth+1) {
				out[k] = v
			}
			continue
		}
		for _, f := range st.Fields.List {
			for _, n := range f.Names {
				var buf bytes.Buffer
				_ = printer.Fprint(&buf, token.NewFileSet(), f.Type)
				inner := fieldSource{name: n.Name, typ: buf.String(), comment: f.Doc.Text(), expr: f.Type}
				for k, v := range secretProblems(key+"."+n.Name, inner, structs, ref.pkg, depth+1) {
					out[k] = v
				}
			}
		}
	}
	return out
}

// typeRef is a named type: its key in the struct map and the package its own
// unqualified names resolve in ("" for localcfg).
type typeRef struct{ key, pkg string }

// namedTypes are the types a type expression is built from, other than the
// builtin scalars. A name inside a type of another package resolves in that
// package.
func namedTypes(e ast.Expr, pkg string) []typeRef {
	switch x := e.(type) {
	case *ast.StarExpr:
		return namedTypes(x.X, pkg)
	case *ast.ArrayType:
		return namedTypes(x.Elt, pkg)
	case *ast.MapType:
		return namedTypes(x.Value, pkg)
	case *ast.Ident:
		if pkg == "" {
			return []typeRef{{x.Name, ""}}
		}
		return []typeRef{{pkg + "." + x.Name, pkg}}
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			return []typeRef{{id.Name + "." + x.Sel.Name, id.Name}}
		}
	}
	return nil
}

// foreignPackages are the packages whose types Config's fields are built from,
// read as "pkg.Type".
var foreignPackages = []string{"config", "projectpolicy", "policy", "routing", "mobileauth", "rigor"}

// packageStructs reads every struct type the package and the packages its
// fields are built from declare in their non-test files. The comments are read
// too: a nested field's comment says what it holds.
func packageStructs(t *testing.T) map[string]ast.Expr {
	t.Helper()
	out := map[string]ast.Expr{}
	read := func(dir, prefix string) {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("read %s: %v (%d files)", dir, err, len(files))
		}
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ParseComments)
			if err != nil {
				t.Fatalf("parse %s: %v", name, err)
			}
			for _, d := range file.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok {
					continue
				}
				for _, sp := range gd.Specs {
					if ts, ok := sp.(*ast.TypeSpec); ok {
						out[prefix+ts.Name.Name] = ts.Type
					}
				}
			}
		}
	}
	read(".", "")
	for _, p := range foreignPackages {
		read(filepath.Join("..", p), p+".")
	}
	return out
}

// secretHeldRE matches the ways a comment states that the value itself is in
// the field or sent with it, and not the ways the tree already states the
// opposite — the credentials block's "whose secret value this file never
// holds", the tokens' "each token's value in the service's bundle and nowhere
// else", the mailbox's "the config holds the NAME of the OS keychain item the
// key lives at". A secret named by a key is fine; a secret value held by one is
// not. Other words may sit between the verb and the secret word, but not a
// sentence end.
var secretHeldRE = regexp.MustCompile(`(?i)\b(holds?|carries|stores|keeps|contains)\b[^.\n]{0,40}?\b(secret|token|password|passphrase|credential|api[ _]key)s?\b`)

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

var secretNameRE = regexp.MustCompile(`(?i)(secret|token|password|passphrase|credential|key)`)

// scalarShape is whether a type is a string, or a container of one — the shape
// a secret value would be held in. A named type is not here: its own fields
// are checked by secretProblems, and the tree's secret-shaped keys hold a
// record (config.ProjectSecret, config.BitbucketToken) whose value lives in a
// secret store. Nor is a switch:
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

func TestWithProjectKeysOfKeepsPersonalKeys(t *testing.T) {
	mine := &Config{Name: "a", MaxParallel: 7, User: "me", LayerGeneration: "5"}
	pub := &Config{Name: "a", MaxParallel: 33, User: "other"}
	got := mine.WithProjectKeysOf(pub)
	if got.MaxParallel != 33 || got.User != "me" || got.LayerGeneration != "5" || mine.MaxParallel != 7 {
		t.Errorf("overlay = %+v (source %+v)", got, mine)
	}
}

func TestWithProjectKeysOfSharesNoPointerWithThePublishedView(t *testing.T) {
	pub := &Config{Name: "a", Budget: &Budget{Mode: "enforce"}}
	got := (&Config{Name: "a"}).WithProjectKeysOf(pub)
	got.Budget.Mode = "off"
	if pub.Budget.Mode != "enforce" {
		t.Errorf("the overlay shares its budget block with the published view: %q", pub.Budget.Mode)
	}
}

// TestProjectPartWritesTheOldCacheNames pins that the published project
// document keeps the old cache keys and never a second spelling (D2646): a
// merge with a node written by an earlier release would otherwise hold both.
func TestProjectPartWritesTheOldCacheNames(t *testing.T) {
	c, err := Parse([]byte(`version: 3
name: p
gcp_project: proj-one
region: us-east5
runs_bucket: runs-one
model_prices:
    moonshotai/kimi-k3:
        input_per_m: 4.5
        output_per_m: 22.5
        cache_write_5m_per_m: 5.625
        cache_read_per_m: 0.5
        cache_write_1h_mult: 2.5
        image_tokens: 6000
`))
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.ProjectPart().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, bad := range []string{"_per_m: 5.625", "cache_read_per_m", "_mult"} {
		if strings.Contains(got, bad) {
			t.Errorf("the project document carries %s:\n%s", bad, got)
		}
	}
	for _, want := range []string{"cache_read: 0.1111", "cache_write_5m: 1.25", "cache_write_1h: 2.5", "input_per_m: 4.5"} {
		if !strings.Contains(got, want) {
			t.Errorf("the project document lacks %s:\n%s", want, got)
		}
	}
	if m := c.ModelPrices["moonshotai/kimi-k3"]; m.CacheReadPerM == nil {
		t.Error("ProjectPart changed the owner's own config")
	}
}
