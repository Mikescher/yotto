//go:build tools

// Keeps the dependencies of the generators in _gen (ignored by ./... and go mod tidy) in go.mod and go.sum.
package yotto

import (
	_ "git.blackforestbytes.com/BlackForestBytes/goext/bfcodegen"
	_ "github.com/evanw/esbuild/pkg/api"
)
