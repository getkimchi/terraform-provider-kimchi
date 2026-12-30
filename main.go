// The documentation under docs/ is generated from the provider schemas, the
// examples and templates/index.md. Run `make docs` (or `go generate .`) to
// refresh it after a schema or an example changes.
//go:generate go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.25.0 generate --provider-name kimchi

package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/getkimchi/terraform-provider-kimchi/internal/provider"
)

var version = "dev"

func main() {
	debug := flag.Bool("debug", false, "run the provider in debug mode")
	flag.Parse()

	opts := providerserver.ServeOpts{
		Address: "registry.terraform.io/getkimchi/kimchi",
		Debug:   *debug,
	}

	if err := providerserver.Serve(context.Background(), provider.New(version), opts); err != nil {
		log.Fatal(err)
	}
}
