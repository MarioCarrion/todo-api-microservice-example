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

	mu      sync.Mutex // protects secrets, not held while reading from Vault
	secrets map[string]*secret
}

// secret is a secret read from Vault, or being read. Calls for a secret being read wait for done and share the
// result, values and err are set before done is closed. A secret that couldn't be read is removed from the cache
// before done is closed, so the next call reads it again.
type secret struct {
	done   chan struct{}
	values map[string]string
	err    error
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
		secrets: make(map[string]*secret),
	}, nil
}

// Get retrieves a value from vault using the KV engine. The actual key selected is determined by the value
// separated by the colon. For example "database:password" will retrieve the key "password" from the path
// "database".
func (p *Provider) Get(v string) (string, error) {
	// <path>/data/<path-secret>:key
	pathSecret, key, ok := strings.Cut(v, ":")
	if !ok || pathSecret == "" || key == "" || strings.Contains(key, ":") {
		// The value is not included, it may be a secret set by mistake instead of a reference to one.
		return "", internal.NewErrorf(internal.ErrorCodeInvalidArgument, "invalid secret reference, expected <path>:<key>")
	}

	values, err := p.secret(pathSecret)
	if err != nil {
		return "", err
	}

	val, ok := values[key]
	if !ok {
		return "", internal.NewErrorf(internal.ErrorCodeUnknown, "key %q not found in secret %q", key, pathSecret)
	}

	return val, nil
}

// secret returns the values of the secret, reading it from Vault the first time it is requested. Concurrent calls
// for the same secret share one read.
func (p *Provider) secret(pathSecret string) (map[string]string, error) {
	p.mu.Lock()

	sec, ok := p.secrets[pathSecret]
	if ok {
		p.mu.Unlock()

		<-sec.done

		return sec.values, sec.err
	}

	sec = &secret{done: make(chan struct{})} //nolint: exhaustruct
	p.secrets[pathSecret] = sec

	p.mu.Unlock()

	sec.values, sec.err = p.read(pathSecret)
	if sec.err != nil {
		p.mu.Lock()
		delete(p.secrets, pathSecret)
		p.mu.Unlock()
	}

	close(sec.done)

	return sec.values, sec.err
}

// read reads the secret from Vault, its values must be strings.
func (p *Provider) read(pathSecret string) (map[string]string, error) {
	res, err := p.client.Read(fmt.Sprintf("%s/data/%s", p.path, pathSecret))
	if err != nil {
		return nil, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "reading")
	}

	if res == nil {
		return nil, internal.NewErrorf(internal.ErrorCodeUnknown, "secret %q not found", pathSecret)
	}

	data, ok := res.Data["data"].(map[string]any)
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
