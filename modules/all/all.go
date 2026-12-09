// Package all links every built-in module into the binary.
package all

import (
	_ "github.com/stacktop/stacktop/modules/docker"
	_ "github.com/stacktop/stacktop/modules/logs"
	_ "github.com/stacktop/stacktop/modules/mysql"
	_ "github.com/stacktop/stacktop/modules/nginx"
	_ "github.com/stacktop/stacktop/modules/phpfpm"
	_ "github.com/stacktop/stacktop/modules/system"
	_ "github.com/stacktop/stacktop/modules/systemd"
)
