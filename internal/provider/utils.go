package provider

import (
	"bytes"
	"encoding/json"
	"strings"
)

// codeIn reports whether code is in the codes slice.
func codeIn(code int, codes []int) bool {
	for _, c := range codes {
		if code == c {
			return true
		}
	}
	return false
}

// sensitiveJSONKeys lists normalised JSON field names (see normaliseKey) whose values must be
// redacted in logs and error messages. Based on the aria provider list in
// internal/provider/utils_client_core.go, extended with common secret and header names.
var sensitiveJSONKeys = map[string]bool{
	"password":           true,
	"passwd":             true,
	"secret":             true,
	"clientsecret":       true,
	"privatekey":         true,
	"apikey":             true,
	"xapikey":            true,
	"apitoken":           true,
	"token":              true,
	"accesstoken":        true,
	"refreshtoken":       true,
	"bearer":             true,
	"authorization":      true,
	"proxyauthorization": true,
	"cookie":             true,
	"setcookie":          true,
	"credential":         true,
	"credentials":        true,
	"systemcredentials":  true,
	"passphrase":         true,
}

// redactedValue replaces every sensitive value.
const redactedValue = "<REDACTED>"

// normaliseKey lower-cases a JSON key and strips '_' and '-' so that, for example, `Api-Key`,
// `api_key` and `apiKey` all match `apikey`.
func normaliseKey(key string) string {
	key = strings.ToLower(key)
	return strings.NewReplacer("_", "", "-", "").Replace(key)
}

// isSensitiveKey reports whether a JSON key names a secret.
func isSensitiveKey(key string) bool {
	return sensitiveJSONKeys[normaliseKey(key)]
}

// redactSensitiveKeys walks a JSON structure and replaces the value of every sensitive key with
// "<REDACTED>". The whole value is replaced, including objects and arrays.
func redactSensitiveKeys(data any) any {
	switch v := data.(type) {
	case map[string]any:
		for key, val := range v {
			if isSensitiveKey(key) {
				v[key] = redactedValue
			} else {
				v[key] = redactSensitiveKeys(val)
			}
		}
		return v
	case []any:
		for i, val := range v {
			v[i] = redactSensitiveKeys(val)
		}
		return v
	default:
		return data
	}
}

// scrubToken replaces every literal occurrence of a non-empty token in raw with "[REDACTED]".
func scrubToken(raw []byte, token string) []byte {
	if token == "" {
		return raw
	}
	return bytes.ReplaceAll(raw, []byte(token), []byte("[REDACTED]"))
}

// scrubSecrets replaces every literal occurrence of each non-empty secret in raw with
// "[REDACTED]", in the order given; callers list longer secrets first.
func scrubSecrets(raw []byte, secrets []string) []byte {
	for _, s := range secrets {
		raw = scrubToken(raw, s)
	}
	return raw
}

// redactJSON scrubs the secrets, such as the token, then, when raw is JSON, redacts sensitive
// keys and re-marshals it indented. Non-JSON input is returned with only the secrets scrubbed.
func redactJSON(raw []byte, secrets ...string) []byte {
	raw = scrubSecrets(raw, secrets)
	var data any
	if json.Unmarshal(raw, &data) != nil {
		return raw
	}
	redactSensitiveKeys(data)
	result, err := json.MarshalIndent(data, "", "\t")
	if err != nil {
		return raw
	}
	return scrubSecrets(result, secrets)
}
