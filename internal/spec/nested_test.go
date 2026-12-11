package spec

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestClassifyNested(t *testing.T) {
	tests := []struct {
		path   string
		ok     bool
		seq    string
		runs   []string
		params []string
		item   bool
	}{
		{"/api/projects/{p}/variables/", true, "projects/variables", []string{"projects", "variables"}, []string{"p"}, false},
		{"/api/projects/{p}/variables/{k}/", true, "projects/variables", []string{"projects", "variables"}, []string{"p", "k"}, true},
		{"/api/projects/{p}/variables/{k}", true, "projects/variables", []string{"projects", "variables"}, []string{"p", "k"}, true},
		{"/api/org-units/{o}/team-members/{m}/", true, "org_units/team_members", []string{"org_units", "team_members"}, []string{"o", "m"}, true},
		{"/api/a/{x}/b/c/{y}/d/", true, "a/b/c/d", []string{"a", "b_c", "d"}, []string{"x", "y"}, false},
		{"/api/a/{x}/{y}/", false, "", nil, nil, false},
		{"/api/a/{x}/b/{y}/{z}/", false, "", nil, nil, false},
		{"/api/a/{x}/b{y}/", false, "", nil, nil, false},
		{"/api/a/{x}/", false, "", nil, nil, false},
		{"/{t}/a/{x}/b/", false, "", nil, nil, false},
	}
	for _, tt := range tests {
		np, ok := classifyNested(tt.path, "/api/")
		if tt.path == "/{t}/a/{x}/b/" {
			np, ok = classifyNested(tt.path, "")
		}
		if ok != tt.ok {
			t.Errorf("classifyNested(%q) ok = %v, want %v", tt.path, ok, tt.ok)
			continue
		}
		if !ok {
			continue
		}
		if np.seq != tt.seq || !reflect.DeepEqual(np.runs, tt.runs) ||
			!reflect.DeepEqual(np.params, tt.params) || np.item != tt.item {
			t.Errorf("classifyNested(%q) = %+v", tt.path, np)
		}
	}
}

func TestNestedName(t *testing.T) {
	for runs, want := range map[string]string{
		"projects,variables":         "project_variable",
		"projects,environments,keys": "project_environment_key",
		"v1_projects,vars":           "v1_project_var",
		"caches,entries":             "cache_entry",
	} {
		if got := nestedName(strings.Split(runs, ",")); got != want {
			t.Errorf("nestedName(%s) = %q, want %q", runs, got, want)
		}
	}
}

func TestResolvePath(t *testing.T) {
	const tmpl = "/api/projects/{project}/variables/{key}/"
	got, err := ResolvePath(tmpl, map[string]string{"project": "a b", "key": "K:1?x#y%"})
	if err != nil || got != "/api/projects/a%20b/variables/K:1%3Fx%23y%25/" {
		t.Errorf("ResolvePath = %q, %v", got, err)
	}
	for name, values := range map[string]map[string]string{
		"empty":   {"project": "", "key": "k"},
		"missing": {"key": "k"},
		"slash":   {"project": "a/b", "key": "k"},
	} {
		_, err := ResolvePath(tmpl, values)
		var pe *PathError
		if !errors.As(err, &pe) || pe.Param != "project" {
			t.Errorf("%s: got %v, want a PathError on {project}", name, err)
			continue
		}
		if strings.Contains(err.Error(), "a/b") {
			t.Errorf("%s: error %q must not echo the value", name, err)
		}
	}
	if _, err := ResolvePath(tmpl, map[string]string{"project": "p", "key": "a/b"}); err == nil ||
		!strings.Contains(err.Error(), `path parameter {key}: the value contains "/"`) {
		t.Errorf("slash in key: got %v", err)
	}
}

func TestDiscoverResources_Nested(t *testing.T) {
	specs := mustDiscover(t, mustParseFixture(t, "nested.yaml"))
	byName := map[string]*ResourceSpec{}
	var names []string
	for _, s := range specs {
		names = append(names, s.SingularName)
		byName[s.SingularName] = s
	}
	want := "project,project_environment,project_environment_secret,project_variable"
	if strings.Join(names, ",") != want {
		t.Fatalf("resources = %v, want %s", names, want)
	}

	project := byName["project"]
	if project.ParentParams != nil || project.ImportID != nil {
		t.Errorf("flat project gained nesting: %+v", project)
	}

	v := byName["project_variable"]
	if v.PluralName != "project_variables" || v.ListPath != "/api/projects/{project}/variables/" ||
		v.ItemPath != "/api/projects/{project}/variables/{key}/" || v.IDPathParam != "key" || v.IDField != "key" {
		t.Errorf("variable = %+v", v)
	}
	if !reflect.DeepEqual(v.ParentParams, []ParentParam{{Param: "project", Attr: "project"}}) {
		t.Errorf("variable parents = %+v", v.ParentParams)
	}
	if !reflect.DeepEqual(v.ImportID, []ImportPart{
		{Param: "project", Attr: "project", Sep: ":"}, {Param: "key", Attr: "key"},
	}) {
		t.Errorf("variable import = %+v", v.ImportID)
	}
	fields := fieldsByName(v.Fields)
	if p := fields["project"]; p == nil || !p.Synthetic || p.PathParam != "project" || !p.Required ||
		p.OASName != "" || p.Type != "string" {
		t.Errorf("synthetic project = %+v", p)
	}
	if k := fields["key"]; !k.IsID || !k.PrimaryKey || !k.Writable {
		t.Errorf("key = %+v", k)
	}
	if last := v.Fields[len(v.Fields)-1]; last.Name != "project" {
		t.Errorf("synthetic attributes must follow the properties, last is %q", last.Name)
	}

	env := byName["project_environment"]
	envFields := fieldsByName(env.Fields)
	if p := envFields["project"]; p == nil || p.Synthetic || p.PathParam != "project" || p.Type != "integer" {
		t.Errorf("property-backed project = %+v", p)
	}
	if !reflect.DeepEqual(env.ImportID, []ImportPart{
		{Param: "project", Attr: "project", Sep: "/"}, {Param: "id", Attr: "id"},
	}) {
		t.Errorf("environment import = %+v", env.ImportID)
	}

	secret := byName["project_environment_secret"]
	if !reflect.DeepEqual(secret.ParentParams, []ParentParam{
		{Param: "project", Attr: "project"}, {Param: "environment", Attr: "environment"},
	}) {
		t.Errorf("secret parents = %+v", secret.ParentParams)
	}
	if !reflect.DeepEqual(secret.ImportID, []ImportPart{
		{Param: "project", Attr: "project", Sep: "/"},
		{Param: "environment", Attr: "environment", Sep: "/"},
		{Param: "id", Attr: "id"},
	}) {
		t.Errorf("secret import = %+v", secret.ImportID)
	}
}

func TestDiscoverResources_NestedDeterministic(t *testing.T) {
	first := mustDiscover(t, mustParseFixture(t, "nested.yaml"))
	for i := 0; i < 20; i++ {
		again := mustDiscover(t, mustParseFixture(t, "nested.yaml"))
		if !reflect.DeepEqual(first, again) {
			t.Fatal("nested discovery output differs between runs")
		}
	}
}

// nestedSpec builds a spec with a project collection and a nested variable resource whose item
// schema has the given schema-level lines and properties.
func nestedSpec(collection, item, schemaLines, properties string) string {
	return controlSpec(`
  ` + collection + `:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                key: {type: string}
      responses: {"201": {description: OK}}
  ` + item + `:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object` + schemaLines + `
                properties:` + properties + `
`)
}

func TestDiscoverResources_NestedOverrides(t *testing.T) {
	// x-tf-name renames a nested resource like a flat one.
	doc := strings.Replace(nestedSpec("/projects/{project}/variables/", "/projects/{project}/variables/{key}/",
		"\n                x-primary-key: key", "\n                  key: {type: string}"),
		"  /projects/{project}/variables/:\n", "  /projects/{project}/variables/:\n    x-tf-name: env_var\n", 1)
	specs := mustDiscover(t, parseSpec(t, doc))
	if len(specs) != 1 || specs[0].SingularName != "env_var" || specs[0].PluralName != "env_vars" {
		t.Fatalf("got %+v", specs)
	}
	// x-tf-exclude drops a nested resource before its shape is checked.
	doc = strings.Replace(nestedSpec("/projects/{other}/variables/", "/projects/{project}/variables/{key}/",
		"", "\n                  key: {type: string}"),
		"  /projects/{project}/variables/{key}/:\n", "  /projects/{project}/variables/{key}/:\n    x-tf-exclude: true\n", 1)
	if specs := mustDiscover(t, parseSpec(t, doc)); len(specs) != 0 {
		t.Fatalf("excluded nested resource: got %+v", specs)
	}
	// A parameter name in camelCase gives a snake_case synthetic attribute.
	specs = mustDiscover(t, parseSpec(t, nestedSpec("/projects/{projectId}/variables/",
		"/projects/{projectId}/variables/{key}/", "\n                x-primary-key: key",
		"\n                  key: {type: string}")))
	if f := fieldsByName(specs[0].Fields)["project_id"]; f == nil || f.PathParam != "projectId" {
		t.Fatalf("fields = %v", attributeNames(specs[0].Fields))
	}
}

func TestDiscoverResources_NestedErrors(t *testing.T) {
	const coll, item = "/projects/{project}/variables/", "/projects/{project}/variables/{key}/"
	const keyProps = "\n                  key: {type: string}\n                  value: {type: string}"
	tests := []struct {
		name               string
		coll, item         string
		schema, properties string
		extraPaths         string
		want               []string
	}{
		{name: "no identity", coll: coll, item: item, properties: keyProps,
			want: []string{`resource "project_variable" (/projects/{project}/variables/{key}/)`,
				`no property identifies the resource for the leaf path parameter {key}`, "x-primary-key", "x-tf-exclude"}},
		{name: "identity of wrong type", coll: coll, item: item, properties: "\n                  id: {type: number}",
			want: []string{`property "id": the identity property must have type string or integer, got number`}},
		{name: "parent named like the identity", coll: "/projects/{id}/variables/", item: "/projects/{id}/variables/{key}/",
			properties: "\n                  id: {type: integer}",
			want:       []string{`parent path parameter {id} has the name of the identity property "id"`, "{id_id}"}},
		{name: "single key names a parent", coll: coll, item: item, schema: "\n                x-primary-key: project",
			properties: "\n                  project: {type: string}",
			want:       []string{`x-primary-key "project" names a parent path parameter`}},
		{name: "parent property of wrong type", coll: coll, item: item, schema: "\n                x-primary-key: key",
			properties: keyProps + "\n                  project: {type: object, properties: {a: {type: string}}}",
			want:       []string{`parent path parameter {project} maps to property "project" of type object`}},
		{name: "synthetic name clash", coll: "/projects/{projectId}/variables/", item: "/projects/{projectId}/variables/{key}/",
			schema: "\n                x-primary-key: key", properties: keyProps + "\n                  project_id: {type: string}",
			want: []string{`parent path parameter {projectId} needs attribute "project_id", which property "project_id" already uses`}},
		{name: "synthetic reserved timeouts", coll: "/projects/{timeouts}/variables/", item: "/projects/{timeouts}/variables/{key}/",
			schema: "\n                x-primary-key: key", properties: keyProps,
			want: []string{`parent path parameter {timeouts} gives attribute name "timeouts", which is reserved`}},
		{name: "synthetic reserved items", coll: "/projects/{items}/variables/", item: "/projects/{items}/variables/{key}/",
			schema: "\n                x-primary-key: key", properties: keyProps,
			want: []string{`gives attribute name "items", which is reserved`}},
		{name: "synthetic meta-argument", coll: "/projects/{count}/variables/", item: "/projects/{count}/variables/{key}/",
			schema: "\n                x-primary-key: key", properties: keyProps,
			want: []string{`gives attribute name "count", which is reserved`}},
		{name: "synthetic invalid name", coll: "/projects/{1st}/variables/", item: "/projects/{1st}/variables/{key}/",
			schema: "\n                x-primary-key: key", properties: keyProps,
			want: []string{`parent path parameter {1st} gives attribute name "1st", which is not a valid Terraform name`}},
		{name: "property-backed reserved items", coll: "/projects/{items}/variables/", item: "/projects/{items}/variables/{key}/",
			schema: "\n                x-primary-key: key", properties: keyProps + "\n                  items: {type: string}",
			want: []string{`parent path parameter {items} maps to attribute "items", which is reserved`}},
		{name: "collection with other parameter", coll: "/projects/{other}/variables/", item: item,
			schema: "\n                x-primary-key: key", properties: keyProps,
			want: []string{`collection path "/projects/{other}/variables/" and item path "/projects/{project}/variables/{key}/" do not declare the same parent path parameters`,
				`must be "/projects/{project}/variables/"`}},
		{name: "collection without parent parameter", coll: "/projects/variables/", item: item,
			schema: "\n                x-primary-key: key", properties: keyProps,
			want: []string{`collection path "/projects/variables/" lacks the parent path parameters {project} of item path`,
				`as "/projects/{project}/variables/"`}},
		{name: "duplicate parameter", coll: "/projects/{key}/variables/", item: "/projects/{key}/variables/{key}/",
			schema: "\n                x-primary-key: value", properties: keyProps,
			want: []string{`path parameter {key} appears twice in item path`}},
		{name: "format missing parent", coll: coll, item: item, schema: `
                x-primary-key: "{key}"`, properties: keyProps,
			want: []string{`x-primary-key "{key}": parent path parameter {project} is missing`}},
		{name: "format repeated placeholder", coll: coll, item: item, schema: `
                x-primary-key: "{project}:{key}:{key}"`, properties: keyProps,
			want: []string{`placeholder {key} appears twice`}},
		{name: "format empty separator", coll: coll, item: item, schema: `
                x-primary-key: "{project}{key}"`, properties: keyProps,
			want: []string{`placeholders {project} and the next one need a non-empty separator`}},
		{name: "format leading literal", coll: coll, item: item, schema: `
                x-primary-key: "p-{project}:{key}"`, properties: keyProps,
			want: []string{`a format must start with a {placeholder}`}},
		{name: "format trailing literal", coll: coll, item: item, schema: `
                x-primary-key: "{project}:{key}!"`, properties: keyProps,
			want: []string{`a format must end with a {placeholder}`}},
		{name: "format unclosed", coll: coll, item: item, schema: `
                x-primary-key: "{project}:{key"`, properties: keyProps,
			want: []string{`unclosed {`}},
		{name: "format empty placeholder", coll: coll, item: item, schema: `
                x-primary-key: "{project}:{}"`, properties: keyProps,
			want: []string{`malformed placeholder "{}"`}},
		{name: "format without identity", coll: coll, item: item, schema: `
                x-primary-key: "{project}"`, properties: keyProps,
			want: []string{`no placeholder names the identity property`}},
		{name: "format with a stray brace in a separator", coll: coll, item: item, schema: `
                x-primary-key: "{project}}{key}"`, properties: keyProps,
			want: []string{`unexpected } in separator "}"`}},
		{name: "misplaced x-tf-name on nested item get", coll: coll, item: item,
			schema: "\n                x-primary-key: key", properties: keyProps,
			extraPaths: "x-tf-name-on-get",
			want:       []string{`get operation: x-tf-name is only read on the collection path item`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := nestedSpec(tt.coll, tt.item, tt.schema, tt.properties)
			if tt.extraPaths == "x-tf-name-on-get" {
				doc = strings.Replace(doc, "  "+tt.item+":\n    get:\n", "  "+tt.item+":\n    get:\n      x-tf-name: other\n", 1)
			}
			assertDiscoveryError(t, doc, tt.want...)
		})
	}
}

func TestDiscoverResources_UnsupportedNestedShapesSkipped(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, controlSpec(`
  /things/:
    post:
      responses: {"201": {description: OK}}
  /things/{id}/:
`+okGet+`
  /things/{id}/restart/:
    post:
      responses: {"202": {description: OK}}
  /things/{a}/{b}/:
`+okGet+`
  /things/{id}/parts/{part}/:
`+okGet+`
  /things/{id}/v{n}/:
`+okGet+`
`)))
	if len(specs) != 1 || specs[0].SingularName != "thing" {
		t.Fatalf("got %+v, want only thing", specs)
	}
}
