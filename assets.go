package main

import (
	"os"

	coreassets "github.com/sistematlan/damp/core"
)

func ResolveCoreDir() (string, error) {
	return coreassets.ResolveCoreDir()
}

func MaterializeEmbeddedCore(targetCore string) error {
	return coreassets.Materialize(targetCore)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
