package mux_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	mux "github.com/Nigel2392/mux/v2"
)

type testLocaleKey struct{}

const testDefaultLocale = "en"

// The mount dispatches on the remainder captured by the outer mux while
// passing the original request URL to the nested handler.
func mountLocalizedMux(nested *mux.Mux) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)
		locale, _ := r.Context().Value(testLocaleKey{}).(string)
		if locale == "" {
			locale = vars.Get("locale")
			if locale == "" {
				locale = testDefaultLocale
			}
		}

		path := "/" + strings.Join(vars.GetAll(mux.GLOB), "/")
		resolved, _, _ := nested.Resolve(r.Method, path)
		ctx := context.WithValue(r.Context(), testLocaleKey{}, locale)
		resolved.ServeHTTP(w, r.WithContext(ctx))
	}
}

func wrapTestLocale(root *mux.Mux) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		locale, path := testDefaultLocale, r.URL.Path
		first, remainder, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		if first == "en" || first == "fr" {
			locale, path = first, "/"+remainder
		}

		resolved, _, _ := root.Resolve(r.Method, path)
		ctx := context.WithValue(r.Context(), testLocaleKey{}, locale)
		resolved.ServeHTTP(w, r.WithContext(ctx))
	}
}

func TestNestedMuxLocaleRouting(t *testing.T) {
	markMux := func(name string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Add("X-Mux-Hop", name)
				next.ServeHTTP(w, r)
			})
		}
	}
	notFound := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, name)
		}
	}
	render := func(w http.ResponseWriter, r *http.Request) {
		route := mux.RouteFromContext(r.Context())
		vars := mux.Vars(r)
		w.Header().Set("X-Request-URI", r.URL.RequestURI())
		if _, found := vars.GetAllOK(mux.GLOB); found {
			w.Header().Set("X-Outer-Capture", "present")
		}
		fmt.Fprintf(w, "%s:%s:%s", r.Context().Value(testLocaleKey{}), route.Name, vars.Get("id"))
	}

	for _, mode := range []string{"pre-routing-wrapper", "explicit-mounts"} {
		t.Run(mode, func(t *testing.T) {
			nested := mux.New()
			nested.Use(markMux("nested"))
			nested.NotFoundHandler = notFound("nested miss")
			nested.HandleFunc(mux.GET, "/", render, "index")
			nested.HandleFunc(mux.GET, "/products/<<int:id>>", render, "product")
			nested.HandleFunc(mux.POST, "/products/<<int:id>>", render, "update")

			root := mux.New()
			root.Use(markMux("root"))
			root.NotFoundHandler = notFound("root miss")
			mount := mountLocalizedMux(nested)
			root.Any("/path-to-routes/*", mount)

			var serve http.Handler = root
			if mode == "pre-routing-wrapper" {
				serve = wrapTestLocale(root)
			} else {
				root.Any("/<<regex:locale:en|fr>>/path-to-routes/*", mount)
			}

			for _, tt := range []struct {
				name, method, target, body string
				status                     int
				hops                       []string
			}{
				{"default-index", mux.GET, "/path-to-routes", "en:index:", http.StatusOK, []string{"root", "nested"}},
				{"prefixed-index", mux.GET, "/fr/path-to-routes/", "fr:index:", http.StatusOK, []string{"root", "nested"}},
				{"default-product", mux.GET, "/path-to-routes/products/42", "en:product:42", http.StatusOK, []string{"root", "nested"}},
				{"prefixed-product-with-query", mux.GET, "/fr/path-to-routes/products/42?next=%2Fcatalog", "fr:product:42", http.StatusOK, []string{"root", "nested"}},
				{"explicit-default", mux.GET, "/en/path-to-routes/products/42", "en:product:42", http.StatusOK, []string{"root", "nested"}},
				{"prefixed-post", mux.POST, "/fr/path-to-routes/products/42", "fr:update:42", http.StatusOK, []string{"root", "nested"}},
				{"unsupported-locale", mux.GET, "/xx/path-to-routes/products/42", "root miss", http.StatusNotFound, nil},
				{"unknown-nested-path", mux.GET, "/fr/path-to-routes/missing", "nested miss", http.StatusNotFound, []string{"root"}},
				{"wrong-nested-method", mux.DELETE, "/path-to-routes/products/42", "nested miss", http.StatusNotFound, []string{"root"}},
			} {
				t.Run(tt.name, func(t *testing.T) {
					rec := httptest.NewRecorder()
					serve.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.target, nil))
					if rec.Code != tt.status || rec.Body.String() != tt.body {
						t.Fatalf("%s %s: got status %d and body %q, want %d and %q",
							tt.method, tt.target, rec.Code, rec.Body.String(), tt.status, tt.body)
					}
					if got := rec.Header().Values("X-Mux-Hop"); !slices.Equal(got, tt.hops) {
						t.Errorf("middleware calls = %v, want %v", got, tt.hops)
					}
					if tt.status == http.StatusOK {
						if got := rec.Header().Get("X-Request-URI"); got != tt.target {
							t.Errorf("nested handler saw URL %q, want %q", got, tt.target)
						}
						if got := rec.Header().Get("X-Outer-Capture"); got != "" {
							t.Errorf("outer glob capture leaked into nested vars: %q", got)
						}
					}
				})
			}
		})
	}
}
