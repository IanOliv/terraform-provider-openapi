# Nested resources

A nested resource lives below one or more parents in the URL:

```
/projects/{project}/variables/          collection: list (GET), create (POST)
/projects/{project}/variables/{key}/    item: read (GET), update (PATCH/PUT), delete (DELETE)
```

The provider turns such a collection path and item path pair into a resource and a data source,
at any depth. The design is recorded in
[ADR 0014](../architecture/decisions/0014-nested-resources-and-composite-identity.md).


## Names

The non-parameter segments are singularised and joined by `_`; the data source takes the
plural of the last word:

| Paths | Resource | Data source |
|---|---|---|
| `/projects/{project}/variables/` + `/{key}/` | `openapi_project_variable` | `openapi_project_variables` |
| `/projects/{project}/environments/{environment}/secrets/` + `/{secret}/` | `openapi_project_environment_secret` | `openapi_project_environment_secrets` |

`x-tf-name` and `x-tf-exclude` work as on flat resources (collection path item, item path item or
collection `post`), and the service prefix of a manifest applies as usual:
`openapi_ci_project_variable` for service `ci`.


## Parent attributes

Every path parameter before the last one is a parent. It becomes a required attribute named after
the parameter; changing it replaces the resource.

* When the item schema has a property with the parameter's name, that property is the attribute.
  It keeps its type (`string` or `integer`) and is read from API responses.
* Otherwise the provider adds a string attribute that is never sent to the API and never read
  from it: its value is the one in your configuration or import ID.

Reference the parent resource so Terraform creates and destroys in the right order.


## Identity

The last path parameter is filled by the identity of the resource: the property named by
[`x-primary-key`](../architecture/extensions/implemented/x-primary-key.md), else the property
`id`. A nested resource with neither stops the provider at startup. See
[primary-key.md](primary-key.md).


## Example: one level with a composite import ID

```yaml
paths:
  /api/v1/projects/:
    post: …                                  # creates a project
  /api/v1/projects/{id}/:
    get: …                                   # Project, with id
  /api/v1/projects/{project}/variables/:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: array
                items:
                  $ref: "#/components/schemas/Variable"
    post:
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/VariableWrite"
      responses:
        "201":
          description: Created
  /api/v1/projects/{project}/variables/{key}/:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Variable"
    patch:
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/VariableWrite"
      responses:
        "200":
          description: OK
    delete:
      responses:
        "204":
          description: Deleted
components:
  schemas:
    VariableWrite:
      type: object
      required: [key, value]
      properties:
        key: {type: string}
        value: {type: string}
    Variable:
      type: object
      x-primary-key: "{project}:{key}"   # identity is key; import ID is <project>:<key>
      required: [key, value]
      properties:
        key: {type: string}
        value: {type: string}
```

```hcl
resource "openapi_project" "p" {
  name = "alpha"
}

resource "openapi_project_variable" "mode" {
  project = openapi_project.p.id   # synthetic attribute: Variable has no project property
  key     = "APP:MODE"
  value   = "prod"
}

data "openapi_project_variables" "all" {
  project    = openapi_project.p.id
  depends_on = [openapi_project_variable.mode]
}
```

The provider sends `POST /api/v1/projects/1/variables/` with `{"key": "APP:MODE", "value":
"prod"}` and reads `GET /api/v1/projects/1/variables/APP:MODE/`. Values are URL-path-escaped:
a key `LOG LEVEL` is requested as `…/variables/LOG%20LEVEL/`.

```shell
terraform import openapi_project_variable.mode '1:APP:MODE'
```

Each separator is matched at its first occurrence, so `1:APP:MODE` gives project `1` and key
`APP:MODE`: only the last value may contain the separator.


## Example: two levels with the default import ID

```yaml
  /api/v1/projects/{project}/environments/: …
  /api/v1/projects/{project}/environments/{environment}/: …          # Environment, with id
  /api/v1/projects/{project}/environments/{environment}/secrets/: …
  /api/v1/projects/{project}/environments/{environment}/secrets/{secret}/: …  # Secret, with id
```

```hcl
resource "openapi_project_environment" "e" {
  project = openapi_project.p.id
  name    = "staging"
}

resource "openapi_project_environment_secret" "s" {
  project     = openapi_project.p.id
  environment = openapi_project_environment.e.id
  name        = "token"
}
```

Without a braces `x-primary-key`, the import ID is the parent values then the identity, joined by
`/` in path order:

```shell
terraform import openapi_project_environment_secret.s 1/2/3
```


## Errors

At startup, with a message naming the resource and its item path:

* the nested item schema has no `x-primary-key` and no `id`;
* the collection path declares other parent parameters than the item path, or a flat collection
  path has the same segments but no parent parameters;
* a parent parameter is named like the identity property, appears twice, maps to a property that
  is not a `string` or `integer`, or needs an attribute name that is invalid, reserved
  (`timeouts`, `items`, meta-arguments) or already taken;
* a braces `x-primary-key` misses a parent, repeats a placeholder, has two non-parent
  placeholders, starts or ends with text, or has no separator between two placeholders.

Before any request:

* an import ID that does not match the format, has an empty value, a value with `/`, or a
  non-integer value for an integer parent property;
* an empty parent or identity value, or one containing `/`.


## Not supported

* Identity carried by query parameters, such as GitLab's `?filter[environment_scope]=*`.
* Paths with two consecutive parameters (`/a/{x}/{y}/`) or a segment mixing text and a parameter
  (`/a/{x}/v{n}/`): they are ignored.
* A nested item path without a collection path: ignored, like action paths such as
  `/projects/{project}/archive/`.
