package baota

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestParseCatalog(t *testing.T) {
	catalog, err := ParseCatalog(strings.NewReader(`[
		{"appid":7,"appname":"alpha_one","apptitle":"合成应用","appdesc":"合成描述",
		 "apptype":"SampleGroup","appTypeCN":"合成分类","appstatus":1,
		 "home":"","help":"","icon":"sample.png","sort":1,"reuse":0,"installed":0,
		 "cpu":0,"mem":0,"disk":0,"updateat":0},
		{"appid":7,"appname":"alpha-one","appstatus":1},
		{"appid":8,"appname":"hidden","appstatus":0},
		{"appid":9,"appname":"bad","apptitle":5,"appstatus":1},
		false,
		{"appid":10,"appname":"repeat","appstatus":1},
		{"appid":11,"appname":"repeat","appstatus":0},
		{"appid":12,"appname":"raw/../another","apptype":"UnknownGroup","appstatus":1,"new_capability":true}
	]`), strings.NewReader(`[{"type":"SampleGroup","desc":"合成分类","sort":2}]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Apps) != 3 || len(catalog.Diagnostics) != 4 || len(catalog.Categories) != 1 {
		t.Fatalf("unexpected catalog: %+v", catalog)
	}
	first, second, third := catalog.Apps[0], catalog.Apps[1], catalog.Apps[2]
	validID := regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	if first.Name != "alpha_one" || second.Name != "alpha-one" || first.NumericID != 7 || second.NumericID != 7 ||
		first.Category != "SampleGroup" || first.Title != "合成应用" || len(first.Unsupported) != 0 ||
		first.ID != "baota-616c7068615f6f6e65" || first.ID == second.ID || !validID.MatchString(second.ID) {
		t.Fatalf("unexpected identities: %+v %+v", first, second)
	}
	if third.Name != "raw/../another" || !validID.MatchString(third.ID) || third.Category != "UnknownGroup" ||
		!slices.Contains(third.Unsupported, "new_capability") || !slices.Contains(third.Unsupported, "apptype: unknown category") {
		t.Fatalf("missing unsupported capability: %+v", third)
	}
	if category := catalog.Categories[0]; category != (Category{Name: "SampleGroup", Title: "合成分类", Sort: 2}) {
		t.Fatalf("unexpected category: %+v", catalog.Categories[0])
	}
	for i, diagnostic := range catalog.Diagnostics {
		if diagnostic.Index != i+3 || diagnostic.Err == nil {
			t.Fatalf("unexpected diagnostic: %+v", diagnostic)
		}
		if diagnostic.Index >= 5 && (diagnostic.Name != "repeat" || !errors.Is(diagnostic.Err, ErrDuplicate)) {
			t.Fatalf("expected duplicate-name diagnostic: %+v", diagnostic)
		}
	}
	stable, err := ParseCatalog(strings.NewReader(`[{"appid":1,"appname":"alpha_one","appstatus":1}]`), nil)
	if err != nil || len(stable.Apps) != 1 || stable.Apps[0].ID != first.ID {
		t.Fatalf("unstable identity: %+v, %v", stable, err)
	}
}

func TestParseCatalogInputErrors(t *testing.T) {
	for _, test := range []struct {
		name, catalog, categories string
		want                      error
	}{
		{"oversize", strings.Repeat(" ", MaxJSONBytes+1), "", ErrLimit},
		{"categories oversize", `[]`, strings.Repeat(" ", MaxJSONBytes+1), ErrLimit},
		{"non-array", `{}`, "", ErrInvalid},
		{"null", `null`, "", ErrInvalid},
		{"trailing JSON", `[] []`, "", ErrInvalid},
		{"categories non-array", `[]`, `{}`, ErrInvalid},
		{"duplicate category", `[]`, `[{"type":"SampleGroup"},{"type":"SampleGroup"}]`, ErrDuplicate},
	} {
		t.Run(test.name, func(t *testing.T) {
			var categories io.Reader
			if test.categories != "" {
				categories = strings.NewReader(test.categories)
			}
			if _, err := ParseCatalog(strings.NewReader(test.catalog), categories); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
	for _, input := range []string{
		`[{"appid":1,"appname":"one","appname":"two","appstatus":1},{"appid":2,"appname":"okay","appstatus":1}]`,
		`[{"appid":1,"appname":"","appstatus":1},{"appid":2,"appname":"okay","appstatus":1}]`,
		`[{"appid":1.5,"appname":"bad","appstatus":1},{"appid":2,"appname":"okay","appstatus":1}]`,
		`[{"appid":1,"appname":"bad","appstatus":true},{"appid":2,"appname":"okay","appstatus":1}]`,
		`[{"appid":1,"appname":"bad","appstatus":2},{"appid":2,"appname":"okay","appstatus":1}]`,
	} {
		catalog, err := ParseCatalog(strings.NewReader(input), nil)
		if err != nil || len(catalog.Diagnostics) != 1 || len(catalog.Apps) != 1 || catalog.Apps[0].Name != "okay" {
			t.Fatalf("got %+v, %v", catalog, err)
		}
	}
}

func TestCatalogNamesRemainUnambiguous(t *testing.T) {
	catalog, err := ParseCatalog(strings.NewReader(`[
		{"appid":1,"appname":"alpha","apptitle":5,"appstatus":1}, {"appid":2,"appname":"alpha","appstatus":1},
		{"appid":3,"appname":"beta","appname":"gamma","appstatus":1}, {"appid":4,"appname":"gamma","appstatus":1},
		{"appid":5,"appname":"delta","APPTITLE":"ignored","AppTitle":5,"appstatus":1}
	]`), nil)
	if err != nil || len(catalog.Diagnostics) != 4 || len(catalog.Apps) != 1 {
		t.Fatalf("got %+v, %v", catalog, err)
	}
	for _, row := range catalog.Diagnostics {
		if !errors.Is(row.Err, ErrDuplicate) {
			t.Errorf("row %d: %v", row.Index, row.Err)
		}
	}
	if row := catalog.Apps[0]; row.Name != "delta" || row.Title != "" || len(row.Unsupported) != 2 {
		t.Errorf("unexpected app: %+v", row)
	}
}

const sampleApp = `{
	"appid":42,"appname":"sample_app","apptitle":"合成应用","appdesc":"合成描述",
	"apptype":"SampleGroup","appTypeCN":"合成分类","appstatus":1,
	"appversion":[{"m_version":"2","s_version":["5","6","07"]},{"m_version":"stable","s_version":[]}],
	"field":[
		{"attr":"sample_port","name":"测试端口","type":"number","default":8090,"suffix":"","unit":""},
		{"attr":"sample_label","name":"名称","type":"text","default":"sample"},
		{"attr":"sample_string","name":"字符串","type":"string"},
		{"attr":"second_port","name":"备用端口","type":"port"},
		{"attr":"sample_url","name":"地址","type":"url"},
		{"attr":"enabled","name":"开关","type":"checkbox","default":false},
		{"attr":"sample_text","name":"说明","type":"textarea"},
		{"attr":"sample_json","name":"配置","type":"ace:json"},
		{"attr":"sample_count","name":"数量","type":"number","default":9007199254740993,"suffix":"项","unit":"个"},
		{"attr":"sample_auth","name":"敏感合成字段","type":"PaSsWoRd","default":"synthetic-form-only"},
		{"attr":"DB_PASSWORD","name":"凭据","type":"text","default":"synthetic-key-only"},
		{"attr":"panel_site","name":"站点","type":"site","extra":true}
	],
	"env":[
		{"key":"sample_port","type":"port","default":8090,"desc":"端口"},
		{"key":"INDEPENDENT","type":"string","default":"sample","desc":"独立配置"},
		{"key":"database_ref","type":"database","desc":"合成数据库"},
		{"key":"sample_account","type":"Default_User","default":"synthetic-user-only"},
		{"key":"credential_ref","type":"DEFAULT_PASSWORD","default":"synthetic-env-only"},
		{"key":"system_root","type":"system_path"},
		{"key":"domain_value","type":"domain"}
	],
	"depend":[{"appname":"sample_db","apptype":"SampleGroup","appTypeCN":"合成分类",
	           "appDesc":"合成依赖","appversion":["2","2.05"]}],
	"volumes":{"data":{"type":"path","desc":"合成数据"},"settings":{"type":"file","desc":"合成文件"}},
	"scripts":{"sample":"synthetic-body-only"}
}`

func TestParseConfig(t *testing.T) {
	config, err := ParseConfig(strings.NewReader(sampleApp))
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Versions) != 2 || config.Versions[0].Name != "2" ||
		!slices.Equal(config.Versions[0].Versions, []string{"2.5", "2.6", "2.07"}) ||
		!slices.Equal(config.Versions[1].Versions, []string{"stable"}) ||
		len(config.Depends) != 1 || config.Depends[0].Name != "sample_db" || len(config.Volumes) != 2 || config.Volumes[1].Name != "settings" {
		t.Fatalf("unexpected metadata: %+v", config)
	}
	if len(config.Fields) != 12 || config.Fields[0].Name != "sample_port" || config.Fields[0].Default != int64(8090) ||
		config.Fields[0].Label != "测试端口" || config.Fields[1].Default != "sample" || config.Fields[5].Default != false ||
		config.Fields[8].Default != int64(9007199254740993) || config.Fields[9].Default != nil || config.Fields[10].Default != nil {
		t.Fatalf("unexpected form: %+v", config.Fields)
	}
	wantReasons := []string{
		"depend", "env.credential_ref.type", "env.database_ref.type", "env.domain_value.type",
		"env.sample_account.type", "env.system_root.type", "field.panel_site.extra", "field.panel_site.type", "scripts", "volumes",
	}
	if !slices.Equal(config.Unsupported, wantReasons) {
		t.Errorf("unsupported capability paths: %v, want %v", config.Unsupported, wantReasons)
	}
}

func TestCatalogWithInstallationMetadata(t *testing.T) {
	catalog, err := ParseCatalog(strings.NewReader("["+sampleApp+"]"),
		strings.NewReader(`[{"type":"SampleGroup","desc":"合成分类","sort":2}]`))
	if err != nil || len(catalog.Apps) != 1 || len(catalog.Categories) != 1 || len(catalog.Diagnostics) != 0 {
		t.Fatalf("catalog has %d apps, %d categories, %d diagnostics: %v", len(catalog.Apps), len(catalog.Categories), len(catalog.Diagnostics), err)
	}
	app := catalog.Apps[0]
	category := catalog.Categories[0]
	if app.Name != "sample_app" || app.NumericID != 42 || app.Title != "合成应用" || app.Description != "合成描述" ||
		app.Category != category.Name || app.CategoryTitle != category.Title {
		t.Fatal("catalog did not preserve app display fields and category association")
	}
	config, err := ParseConfig(strings.NewReader(sampleApp))
	if err != nil || !reflect.DeepEqual(app.Config, config) || !slices.Equal(app.Unsupported, config.Unsupported) {
		t.Fatalf("catalog and standalone configuration differ: %v", err)
	}
	if len(app.Config.Versions) != 2 || !slices.Equal(app.Config.Versions[0].SubVersions, []string{"5", "6", "07"}) ||
		!slices.Equal(app.Config.Versions[1].Versions, []string{"stable"}) {
		t.Fatal("catalog did not preserve raw and combined version strings")
	}
	if fields := app.Config.Fields; len(fields) != 12 || fields[0] != (FormField{
		Name: "sample_port", Label: "测试端口", Type: "number", Default: int64(8090),
	}) || fields[8].Suffix != "项" || fields[8].Unit != "个" || !fields[9].Secret || !fields[10].Secret {
		t.Fatal("catalog did not preserve field bindings and metadata")
	}
	if env := app.Config.Env; len(env) != 7 || env[0] != (EnvVariable{
		Key: "sample_port", Type: "port", Default: int64(8090), Description: "端口",
	}) || env[1] != (EnvVariable{
		Key: "INDEPENDENT", Type: "string", Default: "sample", Description: "独立配置",
	}) || !env[3].Secret || env[3].Type != "Default_User" || env[3].Default != nil || !env[4].Secret || env[4].Default != nil {
		t.Fatal("catalog did not preserve environment metadata or discard sensitive defaults")
	}
	if dependencies := app.Config.Depends; len(dependencies) != 1 || !reflect.DeepEqual(dependencies[0], Dependency{
		Name: "sample_db", Category: "SampleGroup", CategoryTitle: "合成分类", Description: "合成依赖", Versions: []string{"2", "2.05"},
	}) {
		t.Fatal("catalog did not preserve the dependency reference and version constraints")
	}
	if !slices.Equal(app.Config.Volumes, []Volume{
		{Name: "data", Type: "path", Description: "合成数据"}, {Name: "settings", Type: "file", Description: "合成文件"},
	}) {
		t.Fatal("catalog did not preserve volume resources")
	}
	if output := fmt.Sprintf("%+v", app); strings.Contains(output, "synthetic-") {
		t.Fatal("catalog exposed a sensitive default or script body")
	}
}

func TestCatalogStillBrowsableWithMalformedConfig(t *testing.T) {
	catalog, err := ParseCatalog(strings.NewReader(`[{
		"appid":42,"appname":"sample","appstatus":1,"apptitle":"合成应用",
		"appversion":[{"m_version":"stable","s_version":[]}],
		"field":[{"attr":"config","type":"ace:json","default":["sample"]}],
		"env":{},"depend":null,"volumes":{},"scripts":{ }
	}]`), nil)
	if err != nil || len(catalog.Apps) != 1 || len(catalog.Diagnostics) != 0 {
		t.Fatalf("got %d apps and %d diagnostics: %v", len(catalog.Apps), len(catalog.Diagnostics), err)
	}
	app := catalog.Apps[0]
	if app.Title != "合成应用" || len(app.Config.Versions) != 1 || len(app.Config.Fields) != 1 ||
		app.Config.Fields[0].Default != nil || len(app.Config.Depends) != 0 || len(app.Config.Volumes) != 0 || len(app.Unsupported) != 2 {
		t.Fatalf("unexpected metadata: %+v", app)
	}
	if !strings.HasPrefix(app.Unsupported[0], "env: ") || !strings.HasPrefix(app.Unsupported[1], "field.config.default: ") {
		t.Errorf("unexpected unsupported reasons: %v", app.Unsupported)
	}
}

func TestParseConfigErrors(t *testing.T) {
	for _, test := range []struct {
		input string
		want  error
	}{
		{`[]`, ErrInvalid},
		{`{"appversion":{}}`, ErrInvalid},
		{`{"depend":{}}`, ErrInvalid},
		{`{"volumes":[]}`, ErrInvalid},
		{`{"appversion":[{"m_version":"v","s_version":["1"]},{"m_version":"v","s_version":["2"]}]}`, ErrDuplicate},
		{`{"appversion":[{"m_version":"v","s_version":["1","1"]}]}`, ErrDuplicate},
		{`{"field":[{"attr":"X","type":"text"},{"attr":"X","type":"text"}]}`, ErrDuplicate},
		{`{"field":[{"attr":"X","type":"number","default":1.5}]}`, ErrInvalid},
		{`{"field":[{"attr":"X","type":"text","default":[]}]}`, ErrInvalid},
		{`{"env":[{"key":"KEY","type":"text"},{"key":"KEY","type":"text"}]}`, ErrDuplicate},
		{`{"depend":[{"appname":"db"},{"appname":"db"}]}`, ErrDuplicate},
		{`{"volumes":{"data":{},"data":{}}}`, ErrDuplicate},
		{strings.Repeat(" ", MaxJSONBytes+1), ErrLimit},
	} {
		if _, err := ParseConfig(strings.NewReader(test.input)); !errors.Is(err, test.want) {
			t.Errorf("input %.140s: got %v, want %v", test.input, err, test.want)
		}
	}
}
