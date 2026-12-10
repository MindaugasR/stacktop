// Package all links every built-in module into the binary.
package all

import (
	_ "github.com/MindaugasR/stacktop/modules/apache"
	_ "github.com/MindaugasR/stacktop/modules/caddy"
	_ "github.com/MindaugasR/stacktop/modules/docker"
	_ "github.com/MindaugasR/stacktop/modules/flow"
	_ "github.com/MindaugasR/stacktop/modules/kafka"
	_ "github.com/MindaugasR/stacktop/modules/laravel"
	_ "github.com/MindaugasR/stacktop/modules/litespeed"
	_ "github.com/MindaugasR/stacktop/modules/logs"
	_ "github.com/MindaugasR/stacktop/modules/mongodb"
	_ "github.com/MindaugasR/stacktop/modules/mysql"
	_ "github.com/MindaugasR/stacktop/modules/nginx"
	_ "github.com/MindaugasR/stacktop/modules/phpfpm"
	_ "github.com/MindaugasR/stacktop/modules/postgres"
	_ "github.com/MindaugasR/stacktop/modules/rabbitmq"
	_ "github.com/MindaugasR/stacktop/modules/redis"
	_ "github.com/MindaugasR/stacktop/modules/supervisor"
	_ "github.com/MindaugasR/stacktop/modules/system"
	_ "github.com/MindaugasR/stacktop/modules/systemd"
)
