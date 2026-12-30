module github.com/tzookb/minyan/apps/web

go 1.25.0

replace (
	github.com/tzookb/minyan => ../..
	github.com/tzookb/minyan/apps/chat => ../chat
)

require (
	github.com/tzookb/minyan v0.0.0
	github.com/tzookb/minyan/apps/chat v0.0.0
	github.com/zendev-sh/goai v0.11.0
)
