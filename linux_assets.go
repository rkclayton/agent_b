//go:build linux

package productdocs

import "embed"

//go:embed web/index.html web/setup.html web/assets web/css web/js prompts/system.md prompts/delegate.md harness.example.json docs/RULES.md docs/BEHAVIOUR.md docs/CONNECTORS.md docs/SKILLS.md docs/INSTALL.md
var LinuxAssets embed.FS
