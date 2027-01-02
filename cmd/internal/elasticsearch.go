package internal

import (
	"context"

	esv7 "github.com/elastic/go-elasticsearch/v7"

	"github.com/MarioCarrion/todo-api-microservice-example/internal"
	"github.com/MarioCarrion/todo-api-microservice-example/internal/envvar"
)

// NewElasticSearch instantiates the ElasticSearch client using configuration defined in environment variables.
func NewElasticSearch(ctx context.Context, _ *envvar.Configuration) (*esv7.Client, error) {
	client, err := esv7.NewDefaultClient()
	if err != nil {
		return nil, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "elasticsearch.Open")
	}

	res, err := client.Info(client.Info.WithContext(ctx))
	if err != nil {
		return nil, internal.WrapErrorf(err, internal.ErrorCodeUnknown, "es.Info")
	}

	// Only the status matters, an error closing the body doesn't mean the client can't be used.
	defer res.Body.Close()

	if res.IsError() {
		return nil, internal.NewErrorf(internal.ErrorCodeUnknown, "es.Info: %s", res.Status())
	}

	return client, nil
}
