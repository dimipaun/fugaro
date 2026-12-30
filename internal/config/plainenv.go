package config

import (
	"regexp"
	"slices"

	"gopkg.in/yaml.v3"
)

// plainLoginRE is a URL with a user or a password in it.
var plainLoginRE = regexp.MustCompile(`://[^/?#\s]*@`)

// PlainEnvProblems judges a plain env: map at path by the rules a secret's
// variable has. No message holds a value: a refused one may be a password.
func PlainEnvProblems(path string, env map[string]string) []Problem {
	var ps []Problem
	for _, name := range sortedKeys(env) {
		at := path + "." + showKey(name)
		switch {
		case !EnvNameRE.MatchString(name):
			ps = append(ps, Problem{Path: at, Message: "must be an upper-case environment variable name"})
		case ReservedEnv(name):
			ps = append(ps, Problem{Path: at, Message: "is reserved for Fugaro or a tool it runs: use another name"})
		}
		if plainLoginRE.MatchString(env[name]) {
			ps = append(ps, Problem{Path: at, Message: "holds a login: take it out of the URL and store it as a secret"})
		}
	}
	return ps
}

// plainEnvShapeProblems refuses what the strict decode of an env: node would
// read as an empty string (null) or refuse without naming the key.
func plainEnvShapeProblems(path string, env *yaml.Node) []Problem {
	if env == nil || env.ShortTag() == "!!null" {
		return nil
	}
	if env.Kind != yaml.MappingNode {
		return []Problem{{Path: path, Line: env.Line, Message: "must be a map of names to values"}}
	}
	var ps []Problem
	for i := 0; i+1 < len(env.Content); i += 2 {
		if v := env.Content[i+1]; v.Kind != yaml.ScalarNode || v.ShortTag() == "!!null" {
			ps = append(ps, Problem{Path: path + "." + showKey(env.Content[i].Value), Line: v.Line, Message: "must be text"})
		}
	}
	return ps
}

// templateEnvClashes refuses a name one template gives both a plain value and a
// secret.
func templateEnvClashes(p string, pr Template) []Problem {
	var ps []Problem
	for _, name := range sortedKeys(pr.Env) {
		holds := func(s Secret) bool { return s.Env == name }
		in := ""
		switch {
		case slices.ContainsFunc(pr.Secrets, holds):
			in = "secrets"
		case slices.ContainsFunc(pr.Publications, func(pub Publication) bool { return slices.ContainsFunc(pub.Secrets, holds) }):
			in = "publications"
		default:
			continue
		}
		ps = append(ps, Problem{Path: p + ".env." + showKey(name), Message: "is also in " + in + ": keep one of them"})
	}
	return ps
}

// dropHeldEnv takes out of each workflow's plain values, and out of sources,
// every name a secret of that workflow holds. A publication's secret counts: the
// agent never gets it, and a plain value in its place would look like it.
func dropHeldEnv(c *Config, sources map[string]string) {
	for name, w := range c.Workflows {
		drop := func(secrets []Secret) {
			for _, s := range secrets {
				if _, ok := w.Env[s.Env]; ok {
					delete(w.Env, s.Env)
					delete(sources, "workflows."+showKey(name)+".env."+s.Env)
				}
			}
		}
		drop(w.Secrets)
		for _, pub := range w.Publications {
			drop(pub.Secrets)
		}
	}
}
