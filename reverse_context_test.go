package mux_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	mux "github.com/Nigel2392/mux/v2"
)

type tenantKey struct{}

type tenantOverride string

type tenantPrefixMatcher struct {
	name string
}

func (m tenantPrefixMatcher) Key() string            { return "tenant" }
func (m tenantPrefixMatcher) Flags() mux.MatcherFlag { return mux.M_CAPTURE | mux.M_IMPLICIT }
func (m tenantPrefixMatcher) Priority() int          { return 100 }
func (m tenantPrefixMatcher) String() string         { return "<<" + m.name + ">>" }
func (m tenantPrefixMatcher) Name() string           { return m.name }
func (m tenantPrefixMatcher) Literal() string        { return "" }

func (m tenantPrefixMatcher) Match(p *mux.PathBuf) (string, bool) {
	seg := p.Consume()
	if seg != "acme" && seg != "globex" {
		return "", false
	}
	return seg, true
}

func (m tenantPrefixMatcher) Format(b io.StringWriter, args []any) (int, error) {
	return m.FormatContext(context.Background(), b, args)
}

func (m tenantPrefixMatcher) FormatContext(ctx context.Context, b io.StringWriter, args []any) (int, error) {
	if len(args) > 0 {
		if ov, ok := args[0].(tenantOverride); ok {
			_, err := b.WriteString(string(ov))
			return 1, err
		}
	}
	tenant, _ := ctx.Value(tenantKey{}).(string)
	if tenant == "" {
		tenant = "acme"
	}
	_, err := b.WriteString(tenant)
	return 0, err
}

type contextEchoResolver struct {
	lastTenant string
}

func (*contextEchoResolver) ServeHTTP(http.ResponseWriter, *http.Request) {}

func (r *contextEchoResolver) Reverse(base string, args ...any) (string, error) {
	return r.ReverseContext(context.Background(), base, args...)
}

func (r *contextEchoResolver) ReverseContext(ctx context.Context, base string, args ...any) (string, error) {
	r.lastTenant, _ = ctx.Value(tenantKey{}).(string)
	if len(args) != 1 {
		return "", mux.ErrNotEnoughVariables
	}
	slug, ok := args[0].(string)
	if !ok {
		return "", mux.ErrInvalidMatcherArg
	}
	return base + slug, nil
}

func (r *contextEchoResolver) Match(vars mux.Variables, path []string) (bool, mux.Variables) {
	vars[mux.GLOB] = path
	return true, vars
}

func TestReverseContextMatcherAndResolver(t *testing.T) {
	router := mux.New()
	tenantRoute := mux.NewRoute(mux.ANY, "/<<tenant>>", nil)
	tenantRoute.Path.Path[0].Matcher = tenantPrefixMatcher{name: "tenant"}

	var capturedArgs []any
	var switchedURL string
	tenantRoute.HandleFunc(mux.GET, "/items/<<slug>>", func(w http.ResponseWriter, r *http.Request) {
		var err error
		capturedArgs, err = mux.ReverseArgs(r)
		if err != nil {
			t.Errorf("ReverseArgs(r) error = %v", err)
			return
		}
		otherCtx := context.WithValue(r.Context(), tenantKey{}, "globex")
		switchedURL, err = mux.RouteFromContext(r.Context()).Path.ReverseContext(otherCtx, capturedArgs...)
		if err != nil {
			t.Errorf("ReverseContext() error = %v", err)
			return
		}
		w.WriteHeader(http.StatusOK)
	}, "item")

	resolver := &contextEchoResolver{}
	tenantRoute.Get("/docs/*", resolver, "docs")
	router.AddRoute(tenantRoute)
	router.Get("/*", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}), "fallback")

	// Valid tenant matches tenantRoute; invalid tenant falls through to fallback glob.
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(mux.GET, "/acme/items/widget", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /acme/items/widget = %d, want 200", rec.Code)
	}
	if !slices.Equal(capturedArgs, []any{"widget"}) {
		t.Fatalf("ReverseArgs skipped implicit tenant = %v, want [widget]", capturedArgs)
	}
	if switchedURL != "/globex/items/widget/" {
		t.Fatalf("switchedURL = %q, want /globex/items/widget/", switchedURL)
	}

	recFallback := httptest.NewRecorder()
	router.ServeHTTP(recFallback, httptest.NewRequest(mux.GET, "/unknown/items/widget", nil))
	if recFallback.Code != http.StatusTeapot {
		t.Fatalf("GET /unknown/items/widget = %d, want 418 fallback", recFallback.Code)
	}

	// Default context reversal.
	if got, err := router.Reverse("item", "widget"); err != nil || got != "/acme/items/widget/" {
		t.Fatalf("Reverse(item, widget) = (%q, %v), want (/acme/items/widget/, nil)", got, err)
	}
	// Context-driven reversal.
	globexCtx := context.WithValue(context.Background(), tenantKey{}, "globex")
	if got, err := router.ReverseContext(globexCtx, "item", "widget"); err != nil || got != "/globex/items/widget/" {
		t.Fatalf("ReverseContext(globex, item, widget) = (%q, %v), want (/globex/items/widget/, nil)", got, err)
	}
	// Explicit typed override.
	if got, err := router.Reverse("item", tenantOverride("globex"), "widget"); err != nil || got != "/globex/items/widget/" {
		t.Fatalf("Reverse(item, override, widget) = (%q, %v), want (/globex/items/widget/, nil)", got, err)
	}
	// Missing explicit variable still errors.
	if _, err := router.Reverse("item", tenantOverride("globex")); !errors.Is(err, mux.ErrNotEnoughVariables) {
		t.Fatalf("Reverse(item, override) err = %v, want ErrNotEnoughVariables", err)
	}
	// Extra plain string errors.
	if _, err := router.Reverse("item", "globex", "widget"); !errors.Is(err, mux.ErrTooManyVariables) {
		t.Fatalf("Reverse(item, string, widget) err = %v, want ErrTooManyVariables", err)
	}
	// ContextResolver receives ctx.
	if got, err := router.ReverseContext(globexCtx, "docs", "guide/intro"); err != nil || got != "/globex/docs/guide/intro" {
		t.Fatalf("ReverseContext(globex, docs, guide/intro) = (%q, %v), want (/globex/docs/guide/intro, nil)", got, err)
	}
	if resolver.lastTenant != "globex" {
		t.Fatalf("ContextResolver received tenant %q, want globex", resolver.lastTenant)
	}
}
