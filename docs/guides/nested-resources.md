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

Every path parameter before the last one is a parent. It becomes a required string attribute;
changing it replaces the resource. The attribute is never sent to the API and never read from it:
its value is the one in your configuration or import ID.

* It is named after the parameter in snake_case: `{project}` gives `project`, `{projectId}`
  gives `project_id`.
* When that name is already an attribute of the resource, or is reserved (`timeouts`, `items`,
  a Terraform meta-argument), it is `parent_<name>`. A property of the item schema with the
  same name is never used as the parent: it describes the child. For
  `/orgs/{name}/teams/{slug}/`, where a team has its own `name`, the parent is `parent_name`:

  ```hcl
  resource "openapi_org_team" "core" {
    parent_name = openapi_org.acme.name   # selects /orgs/acme/teams/
    slug        = "core"
    name        = "Core team"             # the team's own name, sent in the body
  }
  ```

Reference the parent resource so Terraform creates and destroys in the right order.


## Identity

The last path parameter is filled by the identity of the resource: the property named by
[`x-primary-key`](../architecture/extensions/implemented/x-primary-key.md), else the property
`id`. A nested resource with neither is not registered (a warning is logged). See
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
  project = openapi_project.p.id   # parent attribute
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
  project = openapi_project.p.id   # Environment has no project property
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


## Errors and skipped resources

An extension written in the spec that cannot be honoured stops the provider at startup, with a
message naming the resource and its item path: an invalid `x-primary-key` (not a string, no such
property, wrong type, names a parent, or a malformed format: a missing parent, a repeated
placeholder, two non-parent placeholders, leading or trailing text, no separator between two
placeholders), or an invalid `x-tf-name`, `x-tf-exclude` or `x-tf-field-name`. A type name that
collides with another resource also stops it; the message names the nested path and suggests
`x-tf-name` or `x-tf-exclude`.

A nested resource that only its paths and schema make impossible is not registered, and the
provider logs a `[WARN]` line with the reason, so specs that loaded before keep loading:

* no `x-primary-key` and no `id` property, or an `id` that is not a `string` or `integer`;
* a collection path with other parent parameters than the item path, a flat collection path
  with the same segments, two nested paths for one role, or a parameter repeated in the item
  path;
* two properties with the same automatic attribute name;
* a parent attribute whose name and `parent_` fallback are both unusable.

Before any request:

* an import ID that does not match the format, has an empty value or a value with `/`; the
  message states the expected format and never repeats the ID;
* an empty parent or identity value, or one containing `/`. Every value of a nested resource is
  URL-path-escaped. Flat resources keep placing their identity in the path as is, as before.


## Not supported

* Identity carried by query parameters, such as GitLab's `?filter[environment_scope]=*`.
* Paths with two consecutive parameters (`/a/{x}/{y}/`) or a segment mixing text and a parameter
  (`/a/{x}/v{n}/`): they are ignored.
* A nested item path without a collection path: ignored, like action paths such as
  `/projects/{project}/archive/`.
