// Command cloud-aws speaks for Amazon EC2, Amazon Lightsail, AWS App Runner at Persona's cloud_hosts extension point
// (docs/extensions/cloud-providers.md).
package main

import (
	_ "embed"

	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

//go:embed persona-extension.json
var authorManifest []byte

var manifest = pluginkit.PackagedManifest(authorManifest)

func main() { cloud.Main(manifest, build) }
