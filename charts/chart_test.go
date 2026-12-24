// Package charts_test renders the fixture charts in testdata, which are the
// charts of three real servers rebuilt on the library chart mcp-lib, and
// compares them with what those charts render themselves (golden.yaml).
//
// golden.yaml is `helm template t <original chart> -f testdata/<n>/ci.yaml`
// without the comment lines. It is not regenerated here: the originals live in
// other repositories.
package charts_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	if err := os.CopyFS(to, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
}

// chart assembles a fixture and the library in a temporary directory, as
// `helm dependency build` would.
func chart(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	copyTree(t, filepath.Join("testdata", name), dir)
	copyTree(t, "mcp-lib", filepath.Join(dir, "charts", "mcp-lib"))
	return dir
}

func helm(args ...string) (string, error) {
	out, err := exec.Command("helm", args...).Output()
	if e, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("%s", e.Stderr)
	}
	return string(out), err
}

// objects parses manifests into "Kind/name" -> object.
func objects(t *testing.T, manifests string) map[string]any {
	t.Helper()
	dir := t.TempDir()
	copyTree(t, "testdata/canon", dir)
	if err := os.Mkdir(filepath.Join(dir, "files"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "files", "input.yaml"), []byte(manifests), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := helm("template", "c", dir)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]any{}
	for line := range strings.Lines(out) {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var o struct {
			Kind     string
			Metadata struct{ Name string }
		}
		var whole any
		if err := json.Unmarshal([]byte(line), &o); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(line), &whole); err != nil {
			t.Fatal(err)
		}
		all[o.Kind+"/"+o.Metadata.Name] = whole
	}
	return all
}

// diff lists the paths at which got differs from want.
func diff(path string, want, got any) []string {
	w, wok := want.(map[string]any)
	g, gok := got.(map[string]any)
	if wok && gok {
		var out []string
		for k := range w {
			if _, ok := g[k]; !ok {
				out = append(out, "-"+path+"."+k)
			} else {
				out = append(out, diff(path+"."+k, w[k], g[k])...)
			}
		}
		for k := range g {
			if _, ok := w[k]; !ok {
				out = append(out, "+"+path+"."+k)
			}
		}
		return out
	}
	wl, wok := want.([]any)
	gl, gok := got.([]any)
	if wok && gok && len(wl) == len(gl) {
		var out []string
		for i := range wl {
			item := fmt.Sprint(i)
			if m, ok := wl[i].(map[string]any); ok && m["name"] != nil {
				item = fmt.Sprint(m["name"])
			}
			out = append(out, diff(path+"["+item+"]", wl[i], gl[i])...)
		}
		return out
	}
	if !reflect.DeepEqual(want, got) {
		return []string{fmt.Sprintf("~%s: %v, want %v", path, got, want)}
	}
	return nil
}

// The difference that remains. "+" is what the library adds, "-" what the
// original has and the library does not.
var remaining = map[string][]string{
	"mail": nil,
	// The proxy also states at container level what the pod already says.
	// The original also sets metadata.namespace to the release's namespace,
	// where Helm puts the object anyway.
	"netbox": {
		"+Deployment/t-netbox-mcp.spec.template.spec.containers[proxy].securityContext.runAsNonRoot",
		"+Deployment/t-netbox-mcp.spec.template.spec.containers[proxy].securityContext.seccompProfile",
		"-HTTPRoute/t-netbox-mcp.metadata.namespace",
		"-NetworkPolicy/t-netbox-mcp.metadata.namespace",
	},
	"homebox": {
		"+Deployment/t-homebox-mcp.spec.template.spec.containers[proxy].securityContext.runAsNonRoot",
		"+Deployment/t-homebox-mcp.spec.template.spec.containers[proxy].securityContext.seccompProfile",
	},
}

func TestLibraryRendersTheServersManifests(t *testing.T) {
	for name, allowed := range remaining {
		t.Run(name, func(t *testing.T) {
			golden, err := os.ReadFile(filepath.Join("testdata", name, "golden.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			dir := chart(t, name)
			out, err := helm("template", "t", dir, "-f", filepath.Join(dir, "ci.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			want, got := objects(t, string(golden)), objects(t, out)
			if len(want) < 4 {
				t.Fatalf("only %d objects in the golden file", len(want))
			}
			d := diff("", want, got)
			for i := range d {
				d[i] = strings.Replace(d[i], ".", "", 1) // the leading dot
			}
			slices.Sort(d)
			slices.Sort(allowed)
			if !slices.Equal(d, allowed) {
				t.Errorf("difference:\n%s\nexpected:\n%s", strings.Join(d, "\n"), strings.Join(allowed, "\n"))
			}
		})
	}
}

func TestLibraryRefuses(t *testing.T) {
	dir := chart(t, "mail")
	for name, set := range map[string]string{
		"no issuer":              "auth.issuerUrl=",
		"an http issuer":         "auth.issuerUrl=http://access.example",
		"a trailing slash":       "auth.readResourceUrl=https://mcp.example/mail/",
		"no path":                "auth.adminResourceUrl=https://mcp.example",
		"a query":                "auth.readResourceUrl=https://mcp.example/mail?x=1",
		"one path for two":       "auth.adminResourceUrl=https://mcp.example/mail",
		"admin inside read":      "auth.adminResourceUrl=https://mcp.example/mail/admin",
		"read inside admin":      "auth.readResourceUrl=https://mcp.example/mail-admin/x",
		"a host off the route":   "auth.readResourceUrl=https://other.example/mail",
		"no proxy tag":           "proxy.image.tag=",
		"a short digest":         "proxy.image.digest=sha256:abc",
		"nobody admitted":        "networkPolicy.ingressFrom=null",
		"a route with no parent": "httpRoute.parentRefs=null",
	} {
		if _, err := helm("template", "t", dir, "-f", filepath.Join(dir, "ci.yaml"), "--set", set); err == nil {
			t.Errorf("rendered with %s (--set %s)", name, set)
		}
	}
}
