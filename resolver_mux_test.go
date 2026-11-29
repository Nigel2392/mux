package mux_test

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	mux "github.com/Nigel2392/mux/v2"
)

type muxResolverProbe struct {
	name, firstSegment string
	calls              *[]string
}

func (p muxResolverProbe) Match(vars mux.Variables, remainder []string) (bool, mux.Variables) {
	*p.calls = append(*p.calls, p.name)
	first := ""
	if len(remainder) != 0 {
		first = remainder[0]
	}
	if first != p.firstSegment {
		for _, values := range vars {
			if len(values) != 0 {
				values[0] = "discarded"
			}
		}
		vars.Set("rejected", p.name)
		return false, vars
	}
	return true, mux.Variables{"resolver": {p.name}, "remainder": remainder}
}

func (muxResolverProbe) Reverse(base string, _ ...any) (string, error) {
	return base, nil
}

func (muxResolverProbe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	recordMuxResolverRoute(w, r)
}

type muxResolverObservationKey struct{}

type muxResolverObservation struct {
	route *mux.Route
	vars  mux.Variables
}

func recordMuxResolverRoute(w http.ResponseWriter, r *http.Request) {
	got := r.Context().Value(muxResolverObservationKey{}).(*muxResolverObservation)
	got.route = mux.RouteFromContext(r.Context())
	got.vars = mux.Vars(r)
	w.WriteHeader(http.StatusNoContent)
}

func TestResolverSelectionThroughMux(t *testing.T) {
	router := mux.New()
	var calls []string
	probe := func(name, firstSegment string) muxResolverProbe {
		return muxResolverProbe{name: name, firstSegment: firstSegment, calls: &calls}
	}
	render := http.HandlerFunc(recordMuxResolverRoute)
	health := router.Get("/health", render)
	downloads := router.Get("/downloads/*", probe("download-index", ""))
	org := router.Get("/orgs/<<org>>", render)
	project := org.Get("/projects/<<project>>", render)

	// Register the glob endpoints before the overlapping literal and typed
	// routes so that their priority must come from the tree.
	stable := project.Get("/artifacts/*", probe("stable", "stable"))
	preview := project.Get("/artifacts/<<glob:artifact>>", probe("preview", "preview"))
	upload := project.Post("/artifacts/*", probe("upload", "incoming"))
	mirror := router.Get("/orgs/<<tenant>>/projects/<<repo>>/artifacts/*", probe("mirror", "mirror"))
	plain := project.Get("/artifacts/*", render)
	kind := project.Get("/artifacts/<<kind>>/*", probe("kind", "manifest"))
	raw := project.Get("/artifacts/raw/*", probe("raw", "download"))
	index := project.Get("/artifacts", render)
	latest := project.Get("/artifacts/latest", render)
	version := project.Get("/artifacts/<<int:version>>", render)
	archived := project.Get("/artifacts/archive/current", render)
	nextVersion := project.Get("/artifacts-v2/*", probe("new-artifacts", "stable"))
	orgProjects := org.Get("/projects/*", probe("org-projects", "demo"))
	orgSettings := router.Get("/orgs/<<region>>/*", probe("org-settings", "settings"))

	projectVars := mux.Variables{"org": {"acme"}, "project": {"demo"}}
	projectResult := func(resolver string, remainder ...string) mux.Variables {
		vars := maps.Clone(projectVars)
		vars.Set("resolver", resolver)
		vars["remainder"] = remainder
		return vars
	}

	const base = "/orgs/acme/projects/demo/artifacts"
	for _, tt := range []struct {
		name, method, path, attempts string
		route                        *mux.Route
		vars                         mux.Variables
	}{
		{"unrelated-literal", mux.GET, "/health", "", health, nil},
		{"parent-route", mux.GET, "/orgs/acme/projects/demo", "", project, projectVars},
		{"exact-index-before-empty-glob", mux.GET, base, "", index, projectVars},
		{"exact-literal-before-resolvers", mux.GET, base + "/latest", "", latest, projectVars},
		{"typed-sibling-before-resolvers", mux.GET, base + "/42", "", version,
			mux.Variables{"org": {"acme"}, "project": {"demo"}, "version": {"42"}}},
		{"deep-literal-before-resolvers", mux.GET, base + "/archive/current", "", archived, projectVars},
		{"literal-mounted-resolver", mux.GET, base + "/raw/download/icons/a.svg", "raw", raw,
			projectResult("raw", "download", "icons", "a.svg")},
		{"literal-rejection-to-variable-sibling", mux.GET, base + "/raw/manifest/a.svg", "raw kind", kind,
			mux.Variables{"org": {"acme"}, "project": {"demo"}, "kind": {"raw"}, "resolver": {"kind"}, "remainder": {"manifest", "a.svg"}}},
		{"dynamic-rejection-to-shallower-resolver", mux.GET, base + "/stable/a.svg", "kind stable", stable,
			projectResult("stable", "stable", "a.svg")},
		{"rejection-to-second-resolver-on-shared-glob", mux.GET, base + "/preview/a.svg", "kind stable preview", preview,
			projectResult("preview", "preview", "a.svg")},
		{"shared-branch-with-different-capture-names", mux.GET, base + "/mirror/a.svg", "kind stable preview mirror", mirror,
			mux.Variables{"tenant": {"acme"}, "repo": {"demo"}, "resolver": {"mirror"}, "remainder": {"mirror", "a.svg"}}},
		{"all-resolvers-reject-before-plain-glob", mux.GET, base + "/rawl/downloads", "kind stable preview mirror", plain,
			mux.Variables{"org": {"acme"}, "project": {"demo"}, mux.GLOB: {"rawl", "downloads"}}},
		{"wrong-method-resolvers-are-skipped", mux.POST, base + "/incoming/a.svg", "upload", upload,
			projectResult("upload", "incoming", "a.svg")},
		{"matching-method-resolver-rejects", mux.POST, base + "/stable/a.svg", "upload", nil, nil},
		{"nearby-literal-prefix", mux.GET, base + "-v2/stable/a.svg", "new-artifacts", nextVersion,
			projectResult("new-artifacts", "stable", "a.svg")},
		{"nested-rejection-to-ancestor-glob", mux.GET, base + "-v2/missing", "new-artifacts org-projects", orgProjects,
			mux.Variables{"org": {"acme"}, "resolver": {"org-projects"}, "remainder": {"demo", "artifacts-v2", "missing"}}},
		{"top-level-glob-with-own-captures", mux.GET, "/orgs/acme/settings", "org-settings", orgSettings,
			mux.Variables{"region": {"acme"}, "resolver": {"org-settings"}, "remainder": {"settings"}}},
		{"empty-remainder-without-parent-captures", mux.GET, "/downloads", "download-index", downloads,
			mux.Variables{"resolver": {"download-index"}, "remainder": nil}},
		{"no-candidates", mux.GET, "/organizations/acme", "", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkCalls := func(t *testing.T) {
				t.Helper()
				if got := strings.Join(calls, " "); got != tt.attempts {
					t.Errorf("resolver calls = %q, want %q", got, tt.attempts)
				}
			}
			checkVars := func(t *testing.T, vars mux.Variables) {
				t.Helper()
				if (vars == nil) != (tt.vars == nil) || !maps.EqualFunc(vars, tt.vars, slices.Equal) {
					t.Errorf("captures = %v, want %v", vars, tt.vars)
				}
			}
			checkHandler := func(t *testing.T, h http.Handler) {
				t.Helper()
				var got muxResolverObservation
				req := httptest.NewRequest(tt.method, tt.path, nil)
				req = req.WithContext(context.WithValue(req.Context(), muxResolverObservationKey{}, &got))
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				wantStatus := http.StatusNotFound
				if tt.route != nil {
					wantStatus = http.StatusNoContent
				}
				if w.Code != wantStatus || got.route != tt.route {
					t.Errorf("served status %d and route %v, want status %d and route %v", w.Code, got.route, wantStatus, tt.route)
				}
				checkVars(t, got.vars)
			}

			t.Run("Match", func(t *testing.T) {
				calls = nil
				got, vars := router.Match(tt.method, tt.path)
				if got != tt.route {
					t.Errorf("Match selected %v, want %v", got, tt.route)
				}
				checkVars(t, vars)
				checkCalls(t)
			})
			t.Run("Resolve", func(t *testing.T) {
				calls = nil
				h, vars, ok := router.Resolve(tt.method, tt.path)
				if ok != (tt.route != nil) {
					t.Errorf("Resolve reported match=%t, want %t", ok, tt.route != nil)
				}
				checkVars(t, vars)
				checkHandler(t, h)
				checkCalls(t)
			})
			t.Run("ServeHTTP", func(t *testing.T) {
				calls = nil
				checkHandler(t, router)
				checkCalls(t)
			})
		})
	}
}
