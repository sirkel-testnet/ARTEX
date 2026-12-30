package notify

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// This file locks down the **capability boundaries** of the generic Webhook template.
//
// This is the only place in the entire package where "user-supplied strings are evaluated as code", so it must be made clear what it can do,
// what it cannot do, and lock these properties down with tests — otherwise someone may casually add a
// methods, or adding a readFile to FuncMap, the capability surface silently expands while the diff looks
// Just a harmless little function.

// TestTemplateContextHasNoMethods is the most important one.
//
// text/template calls exported methods ({{.Foo}} can both access fields and call methods). So the template context
// Being able to access **any** type with exported methods is equivalent to exposing those methods to template authors.
// The context for this feature is deliberately pure data (exported fields only, zero methods).
//
// If this fails: it means someone added methods to webhookTemplateData / webhookItem.
// Before deciding to allow it, think carefully about whether that method could be used by templates to read things you don't want exposed.
func TestTemplateContextHasNoMethods(t *testing.T) {
	for _, v := range []any{webhookTemplateData{}, webhookItem{}} {
		typ := reflect.TypeOf(v)
		if n := typ.NumMethod(); n != 0 {
			var names []string
			for i := 0; i < n; i++ {
				names = append(names, typ.Method(i).Name)
			}
			t.Fatalf("%s exposes %d methods (%s): text/template can call them,"+
				"This effectively exposes the capabilities of these methods to template authors", typ.Name(), n, strings.Join(names, ", "))
		}
	}
}

// TestTemplateFuncsAreMinimal locks down the set of functions exposed to templates.
//
// Each additional function in FuncMap adds one more capability. Currently only json / jsons, whose purpose is to serialize values
// as a JSON fragment — cannot read files, cannot make requests, cannot execute commands.
func TestTemplateFuncsAreMinimal(t *testing.T) {
	var got []string
	for name := range webhookTemplateFuncs {
		got = append(got, name)
	}
	sort.Strings(got)
	want := []string{"json", "jsons"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Template function set changed: got %v, expected %v. Before adding a function, confirm it does not expand the capability surface"+
			"(cannot read/write files, cannot make network requests, cannot execute commands)", got, want)
	}
}

// TestTemplateCannotReachUnknownData covers out-of-bounds access in templates:
// Accessing something that does not exist must fail rather than echo something back; and failure messages must not leak internal data.
func TestTemplateCannotReachUnknownData(t *testing.T) {
	_, err := renderWebhookBody(`{"x": {{.Environment}}, "y": {{.Env}}}`, singleMsg())
	if err == nil {
		t.Fatal("Accessing a nonexistent field should error")
	}
	// Errors must not expose real content from the template context (vulnerability title/summary).
	for _, leak := range []string{"SQL injection", "Parameter id"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("Template error leaked message content %q: %v", leak, err)
		}
	}
}

// TestTemplateRenderFailsPermanently: a template typo is a configuration error; retries will not self-heal.
// If classified as retryable, one bad template would make every delivery waste three rounds of backoff.
func TestTemplateRenderFailsPermanently(t *testing.T) {
	cfg := map[string]any{
		"url":           "https://example.com/hook",
		"body_template": `{{.Items.`,
	}
	if err := (webhookChannel{}).Validate(cfg); err == nil {
		t.Fatal("Template syntax errors should be caught at save time")
	}
	// Even if validation is bypassed and delivery is attempted directly, it must be judged a permanent failure rather than retried repeatedly.
	_, err := (webhookChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("A bad template should be treated as a permanent failure, got %v", err)
	}
}

// TestTemplateCanOnlyProduceJSON covers the constraint "the template rendering result must be valid JSON".
// It also incidentally blocks usages like "using a template to generate plain text to trigger other protocols".
func TestTemplateCanOnlyProduceJSON(t *testing.T) {
	// Valid template passes.
	ok := map[string]any{"url": "https://example.com/hook", "body_template": `{"t":{{json .Title}}}`}
	if err := (webhookChannel{}).Validate(ok); err != nil {
		t.Fatalf("Valid template should pass validation: %v", err)
	}
	// Must reject when the rendered output is not JSON (rather than sending it as-is).
	bad := map[string]any{"url": "http://127.0.0.1:1/hook", "body_template": `not json {{.Count}}`}
	_, err := (webhookChannel{}).Send(context.Background(), bad, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("Rendering non-JSON should be judged a permanent failure, got %v", err)
	}
	if !strings.Contains(err.Error(), "valid JSON") {
		t.Errorf("Error message should indicate a JSON issue, got %v", err)
	}
}
