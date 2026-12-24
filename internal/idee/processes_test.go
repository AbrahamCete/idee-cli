package idee

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
)

func processClient(t *testing.T, wantPath, body string, inputs *map[string]any) *Client {
	t.Helper()
	return testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != wantPath || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request = %s %s (%s)", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		var req struct {
			Inputs map[string]any `json:"inputs"`
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Errorf("request body: %v", err)
		}
		if inputs != nil {
			*inputs = req.Inputs
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
}

const elevationPath = "/processes/getElevation/execution"

func TestElevation(t *testing.T) {
	var in map[string]any
	c := processClient(t, elevationPath, `{"id":"GetElevacion","values":[648.1129760742188,-9999,-9999.0,null,0]}`, &in)
	points := []Point{sol, {36, -3}, {40, -12}, {38.72, -9.13}, {41, 1}}
	res, err := c.Elevation(context.Background(), points)
	if err != nil {
		t.Fatal(err)
	}
	if in["geom"] != "MULTIPOINT(-3.7038 40.4168,-3 36,-12 40,-9.13 38.72,1 41)" || in["formato"] != "wkt" || in["crs"] != 4326.0 {
		t.Fatalf("inputs = %v", in)
	}
	if res.NoDataCount != 3 || *res.Points[0].ElevationM != 648.1129760742188 {
		t.Fatalf("result = %+v", res)
	}
	for i := 1; i <= 3; i++ {
		if res.Points[i].ElevationM != nil || res.Points[i].Status != StatusNoData {
			t.Errorf("point %d = %+v, want no data", i, res.Points[i])
		}
	}
	if p := res.Points[4]; p.ElevationM == nil || *p.ElevationM != 0 || p.Status != StatusOK {
		t.Errorf("a real 0 m was lost: %+v", p)
	}
	raw, _ := json.Marshal(res.Points[1])
	if strings.Contains(string(raw), "elevation_m") {
		t.Errorf("missing elevation serialized: %s", raw)
	}
	if res.Source.Attribution != "IGN / IDEE" || res.Source.License != "CC-BY 4.0" || res.Source.LicenseURL != LicenseURL {
		t.Errorf("source = %+v", res.Source)
	}
}

func TestElevationFailures(t *testing.T) {
	for _, tt := range []struct{ name, body, want string }{
		{"no data anywhere", `{"values":[-9999]}`, "not_found"},
		{"exception with HTTP 200", `{"code":"InvalidParameterValue","description":"Error updating job"}`, "upstream"},
		{"wrong count", `{"values":[1,2]}`, "upstream"},
		{"missing values", `{"id":"x"}`, "upstream"},
		{"text value", `{"values":["648"]}`, "upstream"},
		{"implausible", `{"values":[99999]}`, "upstream"},
		{"infinity literal", `{"values":[Infinity]}`, "upstream"},
		{"array root", `[1]`, "upstream"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := processClient(t, elevationPath, tt.body, nil).Elevation(context.Background(), []Point{sol})
			wantKind(t, err, tt.want)
		})
	}
	_, err := NewClient().Elevation(context.Background(), make([]Point, MaxElevationPoints+1))
	wantKind(t, err, "validation")
}

const profilePath = "/processes/elevationProfile/execution"

func TestProfile(t *testing.T) {
	body := `{"id":"ElevationProfile","crs":4326,"values":[[-3.7038,40.4168,648.1],[-3.7019,40.418400000000005,658.3],[-3.7,40.42,655.8]],"distancias_sub":[239.9,239.9]}`
	var in map[string]any
	res, err := processClient(t, profilePath, body, &in).Profile(context.Background(), []Point{sol, {40.42, -3.70}}, 300)
	if err != nil {
		t.Fatal(err)
	}
	if in["distance"] != 300.0 || in["withCoord"] != true || in["withDistances"] != true {
		t.Fatalf("inputs = %v", in)
	}
	if res.SampleCount != 3 || math.Abs(res.LengthM-479.8) > 0.2 || res.Samples[2].DistanceM != res.LengthM {
		t.Fatalf("result = %+v", res)
	}
	if *res.MinElevationM != 648.1 || *res.MaxElevationM != 658.3 || math.Abs(*res.AscentM-10.2) > 1e-9 || math.Abs(*res.DescentM-2.5) > 1e-9 {
		t.Fatalf("statistics = %v %v %v %v", *res.MinElevationM, *res.MaxElevationM, *res.AscentM, *res.DescentM)
	}
}

func TestProfileGapsOmitAscent(t *testing.T) {
	body := `{"crs":4326,"values":[[-3.7038,40.4168,-9999.0],[-3.7019,40.4184,658.3],[-3.7,40.42,655.8]],"distancias_sub":[239.9,239.9]}`
	res, err := processClient(t, profilePath, body, nil).Profile(context.Background(), []Point{sol, {40.42, -3.70}}, 300)
	if err != nil {
		t.Fatal(err)
	}
	if res.NoDataCount != 1 || res.AscentM != nil || res.DescentM != nil || res.Samples[0].ElevationM != nil || *res.MinElevationM != 655.8 {
		t.Fatalf("result = %+v", res)
	}
}

func TestProfileSubdividesAxisAlignedLegs(t *testing.T) {
	v, densified := profileVertices([]Point{{40.42, -3.70}, {40.43, -3.70}, {40.43, -3.69}, {40.44, -3.68}}, 300)
	if !densified || len(v) != 1+4+3+1 {
		t.Fatalf("vertices = %d %v", len(v), v)
	}
	for i := 1; i < 8; i++ {
		if d := geodesic(v[i-1], v[i]); d > 300 {
			t.Errorf("step %d = %v m", i, d)
		}
	}
	if _, densified := profileVertices([]Point{{40.42, -3.70}, {40.44, -3.68}}, 300); densified {
		t.Error("diagonal leg was subdivided locally")
	}
}

func TestProfileInconsistentResponses(t *testing.T) {
	const a, b = `[-3.7038,40.4168,648.1]`, `[-3.7,40.42,655.8]`
	for name, tt := range map[string]struct{ body, want string }{
		"other crs":           {`{"crs":25830,"values":[` + a + `,` + b + `],"distancias_sub":[479.8]}`, "upstream"},
		"missing crs":         {`{"values":[` + a + `,` + b + `],"distancias_sub":[479.8]}`, "upstream"},
		"missing distance":    {`{"crs":4326,"values":[` + a + `,` + b + `],"distancias_sub":[]}`, "upstream"},
		"null distance":       {`{"crs":4326,"values":[` + a + `,` + b + `],"distancias_sub":[null]}`, "upstream"},
		"wrong distance":      {`{"crs":4326,"values":[` + a + `,` + b + `],"distancias_sub":[100]}`, "upstream"},
		"null coordinate":     {`{"crs":4326,"values":[[null,40.4168,1],` + b + `],"distancias_sub":[479.8]}`, "upstream"},
		"swapped coordinates": {`{"crs":4326,"values":[[40.4168,-3.7038,1],[40.42,-3.7,1]],"distancias_sub":[479.8]}`, "upstream"},
		"other line":          {`{"crs":4326,"values":[` + b + `,` + a + `],"distancias_sub":[479.8]}`, "upstream"},
		"too few samples":     {`{"crs":4326,"values":[` + a + `],"distancias_sub":[]}`, "upstream"},
		"no data anywhere":    {`{"crs":4326,"values":[[-3.7038,40.4168,-9999],[-3.7,40.42,-9999]],"distancias_sub":[479.8]}`, "not_found"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := processClient(t, profilePath, tt.body, nil).Profile(context.Background(), []Point{sol, {40.42, -3.70}}, 1000)
			wantKind(t, err, tt.want)
		})
	}
}

func TestValidateProfile(t *testing.T) {
	line := []Point{sol, {40.42, -3.70}}
	if err := ValidateProfile(line, 5); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"one point":        ValidateProfile(line[:1], 100),
		"too many points":  ValidateProfile(make([]Point, MaxProfileVertices+1), 100),
		"interval low":     ValidateProfile(line, 4),
		"interval high":    ValidateProfile(line, 20001),
		"repeated point":   ValidateProfile([]Point{sol, sol}, 100),
		"too many samples": ValidateProfile([]Point{sol, {43, -8}}, 100),
	} {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestTransform(t *testing.T) {
	req, err := NewTransformRequest("-3.7038", "40.4168", 4326, 25830)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/processes/coordinatesTransform/execution"
	var in map[string]any
	res, err := processClient(t, path, `{"x":440290.45805394615,"y":4474257.381891726}`, &in).Transform(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(in["points"]) != "[-3.7038 40.4168]" || in["source"] != 4326.0 || in["target"] != 25830.0 {
		t.Fatalf("inputs = %v", in)
	}
	if res.Output.X != 440290.45805394615 || res.Output.Units != "metres" || res.Input.Units != "degrees" || res.Output.EPSG != 25830 {
		t.Fatalf("result = %+v", res)
	}
	for name, body := range map[string]string{
		"infinity":       `{"x":Infinity,"y":Infinity}`,
		"null":           `{"x":null,"y":null}`,
		"missing":        `{"x":440290}`,
		"swapped output": `{"x":4474257,"y":440290}`,
		"zero":           `{"x":0,"y":0}`,
		"exception":      `{"code":"InvalidParameterValue","description":"Error updating job"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := processClient(t, path, body, nil).Transform(context.Background(), req)
			wantKind(t, err, "upstream")
		})
	}
	_, err = NewClient().Transform(context.Background(), TransformRequest{})
	wantKind(t, err, "validation")
}

func TestTransformValidation(t *testing.T) {
	good := []struct {
		x, y     string
		src, dst int
	}{
		{"440290.458", "4474257.38", 25830, 4326}, {"239137.87", "4142432.54", 23030, 25830},
		{"-16.5", "28.3", 4326, 4083}, {"-412305.13", "4926696.67", 3857, 4258},
	}
	for _, g := range good {
		if _, err := NewTransformRequest(g.x, g.y, g.src, g.dst); err != nil {
			t.Errorf("%+v: %v", g, err)
		}
	}
	for _, tt := range []struct {
		x, y     string
		src, dst int
		want     string
	}{
		{"40.4168", "-3.7038", 4326, 25830, "swapped"},
		{"4474257", "440290", 25830, 4326, "swapped"},
		{"1e30", "1e30", 25830, 4326, "outside the range"},
		{"-3.7", "40.4", 4326, 4326, "must differ"},
		{"-3.7", "40.4", 4326, 99999, "not supported"},
		{"-3.7", "40.4", 4326, 4081, "not defined at this position"},
		{"-16.5", "28.3", 4230, 4258, "not defined at this position"},
		{"-16.5", "28.3", 4326, 23030, "not defined at this position"},
		{"x", "40.4", 4326, 25830, "decimal number"},
	} {
		if _, err := NewTransformRequest(tt.x, tt.y, tt.src, tt.dst); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%+v: error = %v", tt, err)
		}
	}
	for in, want := range map[string]int{"25830": 25830, "EPSG:4326": 4326, "epsg:4258": 4258, "025830": 0, "+4326": 0, "EPSG:": 0, "27700": 0} {
		if got, err := ParseEPSG("--from", in); got != want || (err == nil) != (want != 0) {
			t.Errorf("ParseEPSG(%q) = %d, %v", in, got, err)
		}
	}
}
