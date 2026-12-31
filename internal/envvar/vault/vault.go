package vault

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/vault/api"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
)

// requestTimeout is the longest a request to Vault can take. Without one, a Vault that accepts the connection but
// never responds blocks the caller forever.
const requestTimeout = 5 * time.Second

// Provider retrieves secrets from Vault, caching each secret after it is read. It is safe for concurrent use.
type Provider struct {
	path   string
	client *api.Logical

	mu      sync.Mutex // protects results
	results map[string]map[string]string
}

// New ...
func New(token, addr, path string) (*Provider, error) {
	config := &api.Config{ //nolint: exhaustruct
		Address: addr,
		Timeout: requestTimeout,
	}

	client, err := api.NewClient(config)
	if err != nil {
		return nil, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "api.NewClient")
	}

	client.SetToken(token)

	return &Provider{
		path:    path,
		client:  client.Logical(),
		results: make(map[string]map[string]string),
	}, nil
}

// Get retrieves a value from vault using the KV engine. The actual key selected is determined by the value
// separated by the colon. For example "database:password" will retrieve the key "password" from the path
// "database".
func (p *Provider) Get(v string) (string, error) {
	// <path>/data/<path-secret>:key
	pathSecret, key, ok := strings.Cut(v, ":")
	if !ok || pathSecret == "" || key == "" || strings.Contains(key, ":") {
		return "", internal.NewErrorf(internal.ErrorCodeInvalidArgument, "invalid value %q, expected <path>:<key>", v)
	}

	// Held while reading from Vault, so concurrent calls for the same secret read it once.
	p.mu.Lock()
	defer p.mu.Unlock()

	secrets, ok := p.results[pathSecret]
	if !ok {
		var err error

		if secrets, err = p.read(pathSecret); err != nil {
			return "", err
		}

		p.results[pathSecret] = secrets
	}

	val, ok := secrets[key]
	if !ok {
		return "", internal.NewErrorf(internal.ErrorCodeUnknown, "key %q not found in secret %q", key, pathSecret)
	}

	return val, nil
}

// read reads the secret from Vault, its values must be strings.
func (p *Provider) read(pathSecret string) (map[string]string, error) {
	secret, err := p.client.Read(fmt.Sprintf("%s/data/%s", p.path, pathSecret))
	if err != nil {
		return nil, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "reading")
	}

	if secret == nil {
		return nil, internal.NewErrorf(internal.ErrorCodeUnknown, "secret %q not found", pathSecret)
	}

	data, ok := secret.Data["data"].(map[string]any)
	if !ok {
		return nil, internal.NewErrorf(internal.ErrorCodeUnknown, "invalid data in secret %q", pathSecret)
	}

	secrets := make(map[string]string, len(data))

	for k, v := range data {
		val, ok := v.(string)
		if !ok {
			return nil, internal.NewErrorf(internal.ErrorCodeUnknown, "value of %q in secret %q is not a string", k, pathSecret)
		}

		secrets[k] = val
	}

	return secrets, nil
}
