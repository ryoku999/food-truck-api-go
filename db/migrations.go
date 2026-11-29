package db

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var migrations embed.FS

func Migrations() (fs.FS, error) {
	return fs.Sub(migrations, "migrations")
}
