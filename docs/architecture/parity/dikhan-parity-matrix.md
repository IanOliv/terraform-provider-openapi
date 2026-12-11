# Feature parity matrix: Dikhan provider vs this provider (issue #6, final state)

## Method note

- Dikhan sources: `git clone --depth 1 https://github.com/dikhan/terraform-provider-openapi`,
  commit `53c058558db31f8ee3a73f855095d7a21fb96343` (committed 2022-10-16). Read only, nothing
  executed. Dikhan paths are relative to that clone. Dikhan's code is SDK v2 with Swagger 2
  (`docs/how_to.md:28-40`); this provider is OAS3-only (ADR 0005) on the Plugin Framework.
- **Final state, 2026-12-11.** Every path:line of this provider below was checked at the head of
  branch `claude/wonderful-shannon-n4fy0b` after phase 7 (issue #6). Test names were checked to
  exist; acceptance tests ran in the final `make testacc` run recorded in
  [docs/releases/v0.2.0.md](../../releases/v0.2.0.md). Dikhan facts come from the clone or from
  the initial version of this matrix.
- The initial matrix (commit `c89166d`, against this repository at commit `178f57b`) traced the
  nested-path behaviour by hand; the final statuses rest on tests that ran.

Status values: implemented / partial / missing / intentionally excluded / owned by another issue.
Decisions for everything not implemented are in
[ADR 0017](../decisions/0017-dikhan-parity-capabilities-not-implemented.md); the user-facing
mapping is [migrating-from-dikhan.md](../../guides/migrating-from-dikhan.md).


## Matrix: capabilities 1 to 13

| # | Capability | Dikhan mechanism | Final status | This provider: source (path:line, symbol) | Test evidence | Remaining difference |
|---|---|---|---|---|---|---|
| 1 | Status-driven async polling | `x-terraform-resource-poll-enabled`, `-completed-statuses`, `-pending-statuses`, `x-terraform-field-status` (`openapi/openapi_v2_resource.go:64-66`, `openapi/resource_factory.go:349`) | owned by another issue (#4) | No status polling. Create accepts `201`/`200` and update `200` (`Client.Create` `internal/provider/client.go:185,196`; `Client.Update` `:227,238`). Delete retries on `409` and polls `GET` until `404` (`Client.Delete` `:295`). Design: ADR 0009 (Undecided), extension [`x-tf-status`](../extensions/undecided/x-tf-status.md) | Unit: none for polling. Acceptance: `TestAccWidget_disappears` (out-of-band deletion only) | A `202` is an error; no pending or completed status lists. ADR 0017 (a) |
| 2 | Custom resource identifier | `x-terraform-id` on a property (`openapi/openapi_v2_resource.go:57`) | implemented | `x-primary-key` on the item schema: `primaryKey` `internal/spec/identity.go:30`, `checkIdentityType` `:171`; user-set identity attribute `fieldToResourceSchemaAttr` `internal/provider/schema_resource.go:120`; create fallback `withPlannedIdentity` `internal/provider/resource.go:192`; import `DynamicResource.ImportState` `:381` | Unit: `TestPrimaryKey_*` (`internal/spec/identity_test.go`), `TestFieldToResourceSchemaAttr_PrimaryKey`, `TestNewWithEnv_PrimaryKeyRegistration`, `TestWithPlannedIdentity`. Acceptance: `TestAccPrimaryKey_clientAssignedKey`, `TestAccPrimaryKey_manifestClientAssignedKey`, `TestAccPrimaryKey_serverAssignedRenamedKey`, `TestAccPrimaryKey_createResponseWithoutUserKey`, `TestAccPrimaryKey_createResponseWithoutServerKey`, `TestAccParity_twoServicesCombined` | Placed on the schema, naming the property, instead of on the property. No synthetic `id` attribute |
| 3 | Resource type name override | `x-terraform-resource-name` (`openapi/openapi_v2_resource.go:68`) | implemented | `x-tf-name`: `pathNames` `internal/spec/controls.go:205`, `resolveResourceName` `:239`; collisions `buildCatalog` `internal/provider/catalog.go:110`, `collisionError` `:165` | Unit: `TestDiscoverResources_Controls`, `TestDiscoverResources_NameOnPostOperation`, `TestDiscoverResources_AgreeingNames`, `TestDiscoverResources_ControlErrors`, `TestNewWithEnv_RenameCollisionLegacy`, `TestNewWithEnv_RenameCollisionManifestSameService`. Acceptance: `TestAccDiscoveryControls_legacyRenamedResource`, `TestAccDiscoveryControls_manifestRenamedResource`, `TestAccDiscoveryControls_crossServiceNameCollision`, `TestAccParity_twoServicesCombined` | Value is the singular name; no version suffix (row "versioning" below) |
| 4 | Exclude resource from discovery | `x-terraform-exclude-resource` on the root `post` (`openapi/openapi_v2_resource.go:67`) | implemented | `x-tf-exclude`: `pathExcluded` `internal/spec/controls.go:136`, `groupExcluded` `internal/spec/discover.go:227` | Unit: `TestDiscoverResources_ExcludeOnEveryOperation`, `TestDiscoverResources_Controls`, `TestDiscoverResources_ControlErrors`. Acceptance: `TestAccDiscoveryControls_excludedTypesUnknown`, `TestAccParity_twoServicesCombined` (absent from the catalog data source) | Accepted on both path items and every operation, not only `post` |
| 5 | Attribute name override | `x-terraform-field-name` (`openapi/openapi_v2_resource.go:55`), else `terraformutils.ConvertToTerraformCompliantName` | implemented | `x-tf-field-name`: `fieldName` `internal/spec/controls.go:270`; collisions `checkAttributeNames` `internal/spec/field_spec.go:115`; automatic name `toSnakeCase` `internal/spec/strings.go:11` | Unit: `TestDiscoverResources_FieldNameErrors`, `TestDiscoverResources_FieldNameOnReferencedSchema`, `TestRenamedFields_StateRoundTrip`, `TestRenamedFields_ArrayOfObjectsRoundTrip`, `TestToSnakeCase`. Acceptance: `TestAccDiscoveryControls_legacyRenamedResource`, `TestAccParity_twoServicesCombined` | Automatic conversion handles camelCase only; digits, `-`, `.` and `:` are not converted as Dikhan does (`terraform_utils.go:67-95`) |
| 6 | Operation-specific request headers | `x-terraform-header` on `in: header` parameters, one provider attribute per header (`openapi/openapi_v2_headers.go:8`) | implemented | Standard `in: header` parameters: `headerParams` `internal/spec/security.go:224`; provider attribute `headers` `internal/provider/provider.go:114`; resolution `resolveAuth` `internal/provider/auth_config.go:20`; per request `authSettings.prepare` `internal/provider/auth.go:203` | Unit: `TestPrepare_Headers`, `TestConfigure_HeaderClashesWithAPIKeyCredential`, `TestConfigure_EnvFallbacks`. Acceptance: `TestAccAuth_headerOnlyOnDeclaringOperations`, `TestAccAuth_requiredHeaderMissing`, `TestAccAuth_manifestCredentialsStayWithTheirService`, `TestAccParity_twoServicesCombined` | One `headers` map instead of an attribute per header. Required headers are enforced only once a header is configured (ADR 0015) |
| 7 | Authentication schemes | apiKey in header or query, global and per-operation `security`, first listed alternative (`openapi/openapi_spec_authenticator_api.go:24`) | implemented | `classifyScheme` `internal/spec/security.go:120`, `buildResourceAuth` `:157`; `authSettings.prepare` `internal/provider/auth.go:203`, `applyAlternative` `:317`; `credentials` attribute `internal/provider/provider.go:99`; redirect guard `sameOriginRedirects` `internal/provider/client.go:114` | Unit: `TestDiscoverSecuritySchemes_Classification`, `TestDiscoverResources_OperationAuth`, `TestPrepare_Selection`, `TestPrepare_Unsatisfiable`, `TestPrepare_SlotCollisionsUnsatisfiable`, `TestClient_FailsClosedBeforeRequests`, `TestConfigure_ManifestModeBindsVariablesToService`, `TestRedirect_CrossOriginRefused`. Acceptance: `TestAccAuth_bearerCredential`, `TestAccAuth_basicCredential`, `TestAccAuth_apiKeyHeader`, `TestAccAuth_apiKeyQuery`, `TestAccAuth_andAlternative`, `TestAccAuth_orFallback`, `TestAccAuth_perOperationOverride`, `TestAccAuth_missingCredentialFailsBeforeRequests`, `TestAccAuth_legacyTokenIgnoresSpecSecurity`, `TestAccAuth_manifestCredentialsStayWithTheirService`, `TestAccParity_twoServicesCombined` | Superset of Dikhan (adds bearer, basic, cookie). The first *satisfiable* alternative is used. OAuth2, OpenID Connect and mutual TLS are not applied (ADR 0017 (b), (h)) |
| 8 | Token refresh | `x-terraform-refresh-token-url` (`openapi/openapi_v2_security.go:9`) | intentionally excluded | No code. ADR 0015 and [rejected page](../extensions/rejected/x-terraform-refresh-token-url.md); ADR 0017 (b) | Acceptance: `TestAccAuth_missingCredentialFailsBeforeRequests` (an `oauth2` alternative is reported unsupported before any request) | Tokens obtained outside the provider |
| 9 | Immutable: reject the update vs replace | `x-terraform-immutable` refuses the update at apply time (`openapi/resource_factory.go:223`); `x-terraform-force-new` replaces | implemented | `x-immutable` replaces: `isImmutableField` `internal/spec/field_spec.go:407`, `RequiresReplace` in `fieldToResourceSchemaAttr` `internal/provider/schema_resource.go:154-158`. `x-tf-on-change: error` rejects: `rejectsChange` `internal/spec/onchange.go:24`; `DynamicResource.ModifyPlan` `internal/provider/onchange.go:28`, `rejectedChanges` `:121`; re-check before the request in `DynamicResource.Update` `internal/provider/resource.go:283` | Unit: `TestIsImmutableField`, `TestFieldToResourceSchemaAttr_immutable_string`, `TestOnChange_Valid`, `TestOnChange_Errors`, `TestOnChange_IdentityRejected`, `TestOnChange_SchemaModifiers`, `TestRejectedChanges_Walk`, `TestModifyPlan_RejectsOnlyExistingResources`, `TestOnChange_UpdateFailsBeforeRequest`. Acceptance: `TestAccOnChange_rejectAndReplace`, `TestAccParity_twoServicesCombined` (zero write requests) | Rejected at plan time here, at apply time in Dikhan |
| 10 | Nested subresources with parent IDs | Parent path parameters, `<parent>_id` attributes, import `parent/…/id` (`openapi/openapi_v2_resource.go:208-337`, `openapi/resource_factory.go:300-345`) | implemented | `classifyNested` `internal/spec/nested.go:34`, `bindParents` `:139`, `importFormat` `:178`; braces format `parseKeyFormat` `internal/spec/identity.go:73`; `ResolvePath` `internal/spec/types.go:156`; `parseImportID` `internal/provider/nested.go:41`; `DynamicResource.itemPath` `internal/provider/resource.go:432`; nested data source arguments `DynamicDataSource.Read` `internal/provider/datasource.go:108-119` | Unit: `TestClassifyNested`, `TestDiscoverResources_Nested`, `TestDiscoverResources_NestedShapesSkipped`, `TestDiscoverResources_ParentAttributeNames`, `TestParseImportID`, `TestNested_ItemPathEscapedAndChecked`, `TestNested_NameCollisionWithFlatResource`, `TestFlatItemPath_LegacySubstitution`. Acceptance: `TestAccNested_oneLevel`, `TestAccNested_manifest`, `TestAccNested_twoLevel`, `TestAccNested_malformedImportID`, `TestAccNested_parentNameNotFromProperty`, `TestAccNested_idPrefixParameters`, `TestAccParity_twoServicesCombined` | Parent attributes are named after the path parameter. Identity in a query parameter is not supported (ADR 0014) |
| 11 | Values from a plugin configuration file | `terraform-provider-openapi.yaml`: `swagger-url`, `insecure_skip_verify`, `schema_configuration` with `default_value`, `cmd`, external file (`docs/plugin_configuration_schema.md:65-100`, `openapi/plugin_config_services.go`) | intentionally excluded | ADR 0017 (c). Several services through the service manifest instead: `LoadManifest` `internal/spec/manifest.go:81`, `loadManifestCatalog` `internal/provider/provider.go:523` | Acceptance (manifest): `TestAccManifest_twoServicesCrossReference`, `TestAccParity_twoServicesCombined` | No command execution, no side file; Terraform variables and `OPENAPI_*` variables instead |
| 12 | Telemetry | `telemetry.graphite`, `telemetry.http_endpoint` (`openapi/plugin_config_telemetry*.go`) | intentionally excluded | ADR 0017 (d). Structured logs: `Client.logCall` `internal/provider/client.go:415` | Unit: `TestClient_ErrorsAndLogsScrubSecrets`, `TestConfigure_LogsNoCredentialValues` (logs carry no secrets) | No metrics; `TF_LOG` instead |
| 13 | Per-resource host override, multi-region | `x-terraform-resource-host`, `x-terraform-provider-multiregion-fqdn`, `x-terraform-provider-regions` (`openapi/openapi_v2_resource.go:69`, `openapi/openapi_v2_backend_configuration.go:13-14`) | intentionally excluded | ADR 0007, ADR 0017 (e). Aliases bound to a service: `OpenAPIProvider.resolveService` `internal/provider/provider.go:335`; mismatch refused in `DynamicResource.Configure` `internal/provider/resource.go:56`, `serviceMismatchDetail` `:85` | Acceptance: `TestAccManifest_sameServiceTwoEnvironments`, `TestAccManifest_twoServicesCrossReference`, `TestAccManifest_serviceMismatch` | Region and host are chosen by provider alias, never by the spec |


## Other Dikhan features

| Dikhan feature | Dikhan source | Final status | This provider: source | Test evidence |
|---|---|---|---|---|
| `x-terraform-computed` (optional and computed) | `openapi/openapi_v2_resource.go:58` | implemented as `x-computed` | `isComputedField` `internal/spec/field_spec.go:396`; optional and computed when writable in `fieldToResourceSchemaAttr` `internal/provider/schema_resource.go:146-149` | Unit: `TestIsComputedField`, `TestFieldToResourceSchemaAttr_computed_readonly`. Acceptance: none specific |
| `x-terraform-sensitive` | `openapi/openapi_v2_resource.go:54` | implemented as `x-sensitive`, plus a name heuristic | `isSensitiveField` `internal/spec/sensitive.go:29` | Unit: `TestIsSensitiveField`, `TestFieldToResourceSchemaAttr_sensitive_string`, `TestDiscoverResources_RenamedFieldKeepsSensitivity`, `TestProviderSchema_SecretsAreSensitive` |
| `x-terraform-ignore-order`, `x-ignore-order` | `openapi/openapi_v2_resource.go:59-60` | implemented as `x-unordered`, different state | `isUnorderedField` `internal/spec/field_spec.go:413`; `sortListModifier` `internal/provider/schema_resource.go:30` | Unit: `TestIsUnorderedField`, `TestFieldToResourceSchemaAttr_array_unordered_unique_strings`, `TestFieldToResourceSchemaAttr_array_unordered_nonunique`, `TestJsonToAttrField_list_sorted`, `TestJsonToAttrField_set_unordered_unique`. Dikhan keeps the configured order; here the list is sorted or a set |
| `x-terraform-resource-timeout` (default 10 minutes, `openapi/resource_factory.go:31`) | `openapi/openapi_v2_resource.go:63` | implemented as `x-timeout` (default 20 minutes) | `operationTimeout` `internal/spec/discover.go:378`; `resolveTimeout` `internal/provider/resource.go:524` | Unit: `TestDiscoverResources_Timeouts`, `TestResolveTimeout_defaults_to_20m_when_no_spec_and_null_block`, `TestResolveTimeout_user_value_overrides_spec_default` |
| `x-terraform-force-new` | `openapi/openapi_v2_resource.go:53` | implemented as `x-immutable` | see capability 9 | Acceptance: `TestAccOnChange_rejectAndReplace` (replacement step) |
| `x-terraform-authentication-scheme-bearer` | `openapi/openapi_v2_security.go:8` | intentionally excluded; OAS3 `http` bearer is implemented | `classifyScheme` `internal/spec/security.go:132-133` | Acceptance: `TestAccAuth_bearerCredential` |
| `x-terraform-provider-regions` | `openapi/openapi_v2_backend_configuration.go:14` | intentionally excluded | ADR 0007, ADR 0017 (e) | see capability 13 |
| Data source instance `<resource>_instance` | `openapi/data_source_instance_factory.go`; `docs/how_to.md:380-404` | intentionally excluded | ADR 0017 (f); list data sources `OpenAPIProvider.DataSources` `internal/provider/provider.go:406` | Alternative (HCL filter over the list data source): `TestAccParity_twoServicesCombined` |
| Collection data source with `filter` blocks, exactly one match | `openapi/data_source_factory.go:56,107-123`; `docs/how_to.md:406-475` | partial | List data source returning every item, no filter argument, one `GET` without pagination: `DynamicDataSource.Read` `internal/provider/datasource.go:89`, `Client.List` `internal/provider/client.go:248` | Acceptance: `TestAccManifest_dataSources`, `TestAccNested_oneLevel`, `TestAccNested_twoLevel`, `TestAccParity_twoServicesCombined`. Filtering is done in HCL (ADR 0017 (f)) |
| `x-terraform-complex-object-legacy-config` | `docs/major_version_release_notes/openapi_terraform_provider_v2.0.0.md:98` (deprecated) | not applicable | Objects are nested attributes (`fieldToResourceSchemaAttr` `internal/provider/schema_resource.go:107`) | n/a |
| `x-terraform-write-only` | not found in the clone | not applicable | Writability from `readOnly` and the request body: `isWritableField` `internal/spec/field_spec.go:420` | n/a |
| `x-terraform-preferred-parent`, `x-terraform-preferred-name` | only a comment (`openapi/openapi_v2_resource.go:304`) | not applicable | n/a | n/a |
| Resource name versioning (`_v1` from the path) | `openapi/openapi_v2_resource.go:169-202`; `docs/how_to.md:20-24` | owned by another issue (#2) | ADR 0017 (g); `x-tf-name` distinguishes versions meanwhile | n/a |
| Resource name collision handling | `docs/how_to.md:1439-1463` (colliding resources are not exposed) | implemented, fail-closed | `buildCatalog` `internal/provider/catalog.go:110`, `collisionError` `:165` | Unit: `TestBuildCatalog_ResourceCollisionAcrossServices`, `TestBuildCatalog_CollisionWithinOneService`, `TestBuildLegacyCatalog_Collision`. Acceptance: `TestAccDiscoveryControls_crossServiceNameCollision`. A collision stops the provider at startup instead of hiding the resources |
| Path collision handling | `docs/how_to.md:1432-1437` | implemented, fail-closed | Competing collection or item paths: `DiscoverResources` `internal/spec/discover.go:109-116` | Unit: `TestDiscoverResources_ControlErrors` (cases "competing item paths", "competing collection paths") |
| Provider `User-Agent` | `openapi/openapi_client.go:112-113` | implemented | `userAgentPrefix` `internal/provider/client.go:40`, set in `newClient` `:79` | Unit: `TestClient_ErrorsAndLogsScrubSecrets`, `TestClient_CompatibilitySendsTokenEverywhere`. Acceptance: every `TestAccAuth_*` test through `assertEvery`, `TestAccParity_twoServicesCombined` |
| Backend configuration from the spec (`host`, `basePath`, `schemes`) | `openapi/openapi_v2_backend_configuration.go`; `docs/how_to.md:42-160` | partial | Base URL from the `url` attribute or `OPENAPI_URL` / `OPENAPI_<SERVICE>_URL` only (`OpenAPIProvider.Schema` `internal/provider/provider.go:86`); OAS3 `servers` is not read | Acceptance: every httptest acceptance test sets the URL this way |
| `insecure_skip_verify` for the spec download | `openapi/plugin_config_services.go:63` | missing | Spec and manifest downloads always verify TLS: `readSource` `internal/spec/loader.go:37`, `fetchSource` `internal/spec/manifest.go:248`. The `insecure` attribute applies to API calls only (`internal/provider/provider.go:124`) | n/a |
| Plugin-name-driven multi-service (symlinked binaries) | `docs/plugin_configuration_schema.md:14-34` | implemented differently: service manifest | `LoadManifest` `internal/spec/manifest.go:81`; `OpenAPIProvider.resolveService` `internal/provider/provider.go:335` | Acceptance: `TestAccManifest_twoServicesCrossReference`, `TestAccManifest_dataSources`, `TestAccParity_twoServicesCombined` |


## Counts (capabilities 1 to 13, final)

- implemented: 8 (2, 3, 4, 5, 6, 7, 9, 10)
- partial: 0
- missing: 0
- intentionally excluded: 4 (8, 11, 12, 13)
- owned by another issue: 1 (1, issue #4)


## History: initial counts (commit `c89166d`)

- implemented: 0
- partial: 4 (1 async polling, 5 attribute name, 7 auth, 9 immutable/force-new)
- missing: 8 (2, 3, 4, 6, 8, 10, 11, 12)
- intentionally excluded: 1 (13)

Changes since then: phases 2 to 6 implemented 2, 3, 4, 5, 6, 7, 9 and 10; ADR 0015 excluded 8;
ADR 0017 excluded 11 and 12 and assigned 1 to issue #4, whose ADR 0009 it already was.


## Corrections to the initial matrix

- The initial matrix said Dikhan had only an instance data source. Dikhan also has a collection
  data source with `filter` blocks that must match exactly one item
  (`openapi/data_source_factory.go:107-123`). It is listed above as partial.
- "Per-spec insecure TLS for spec retrieval" was partial with the spec loader unchecked. Both
  loaders were read: neither has a TLS option, so the row is missing.
- ADR 0006 listed `x-ignore-order`; the implemented extension is `x-unordered` and the provider
  does not read `x-ignore-order`. A note was added to ADR 0006.


## Open verification gaps

- Dikhan runtime behaviour was not executed; Dikhan test names are cited as coverage only.
- `x-computed` has unit tests but no acceptance test of its own.
- Mutual TLS, OpenID Connect and OAuth2 have no test beyond the unsupported-scheme diagnostic.
