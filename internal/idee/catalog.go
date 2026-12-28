package idee

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/AbrahamCete/idee-cli/internal/jsonx"
)

var exclusions = []Exclusion{
	{"address", "addresses and geocoding belong to CartoCiudad"},
	{"flood coverages (api-coverages.idee.es)", "flood hazard belongs to inundabilidad-cli"},
	{"processes (api-processes.idee.es)", "elevation, elevation profiles, and coordinate transformations belong to ign-cli"},
}

// Catalog lists the exposed collections and checks that IDEE still offers them.
func (c *Client) Catalog(ctx context.Context) (*CatalogResult, error) {
	const name = "collections"
	res, err := c.get(ctx, "/collections", url.Values{"f": {"json"}}, name)
	if err != nil {
		return nil, err
	}
	if err := jsonx.Validate(ctx, res.body, jsonx.Options{MaxDepth: 32, ReservedKeys: []string{"collections", "id"}}); err != nil {
		return nil, safetyError(err, name)
	}
	var body struct {
		Collections []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"collections"`
	}
	if err := json.Unmarshal(res.body, &body); err != nil {
		return nil, &UpstreamError{Message: "IDEE returned an unexpected JSON shape for " + name}
	}
	if len(body.Collections) == 0 {
		return nil, &UpstreamError{Message: "IDEE returned an empty list for " + name}
	}
	titles := map[string]string{}
	for _, it := range body.Collections {
		titles[it.ID] = it.Title
	}
	out := &CatalogResult{Sources: []Source{c.source("IDEE OGC API Features")}, Excluded: exclusions}
	for _, col := range collections {
		title, ok := titles[col.id]
		out.Collections = append(out.Collections, CatalogEntry{ID: col.id, Kind: col.kind, Title: title, Available: ok, Scope: col.scope})
	}
	return out, nil
}
