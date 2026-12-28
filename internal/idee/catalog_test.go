package idee

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestCatalogChecksAvailability(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/collections" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		reply(w, `{"collections":[{"id":"portnode","title":"Puertos"},{"id":"address","title":"Direcciones"}]}`)
	})
	res, err := c.Catalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Collections) != 7 || len(res.Sources) != 1 || len(res.Excluded) != 3 {
		t.Fatalf("catalog = %+v", res)
	}
	for _, e := range res.Collections {
		if e.ID == "address" {
			t.Error("address is exposed")
		}
		if e.Available != (e.ID == "portnode") {
			t.Errorf("%s available = %v", e.ID, e.Available)
		}
	}
	delegated := false
	for _, e := range res.Excluded {
		delegated = delegated || (strings.Contains(e.ID, "api-processes.idee.es") && strings.Contains(e.Reason, "ign-cli"))
	}
	if !delegated {
		t.Errorf("exclusions do not send terrain queries to ign-cli: %+v", res.Excluded)
	}
}

func TestCatalogRejectsUnusableLists(t *testing.T) {
	for name, body := range map[string]string{
		"empty":     `{"collections":[]}`,
		"missing":   `{}`,
		"wrong":     `{"collections":[1]}`,
		"duplicate": `{"collections":[],"collections":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := testClient(t, func(w http.ResponseWriter, r *http.Request) { reply(w, body) }).Catalog(context.Background())
			wantKind(t, err, "upstream")
		})
	}
}
