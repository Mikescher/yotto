package yotto

import (
	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

var (
	ErrInternal = exerr.TypeInternal
	ErrPanic    = exerr.TypePanic
	ErrWrap     = exerr.TypeWrap

	ErrConfig = exerr.NewType("CONFIG", new(500))

	ErrRouteNotFound  = exerr.NewType("ROUTE_NOT_FOUND", new(404))
	ErrEntityNotFound = exerr.NewType("ENTITY_NOT_FOUND", new(404))
	// message is shown to the user as is
	ErrValidation = exerr.NewType("VALIDATION", new(400))

	ErrUnauthorized  = exerr.NewType("UNAUTHORIZED", new(401))
	ErrForbidden     = exerr.NewType("FORBIDDEN", new(403))
	ErrCSRF          = exerr.NewType("CSRF_TOKEN_INVALID", new(403))
	ErrRateLimited   = exerr.NewType("RATE_LIMITED", new(429))
	ErrWrongPassword = exerr.NewType("WRONG_PASSWORD", new(401))

	ErrDatabase   = exerr.NewType("DATABASE", new(500))
	ErrMigration  = exerr.NewType("MIGRATION", new(500))
	ErrFilesystem = exerr.NewType("FILESYSTEM", new(500))
	ErrRender     = exerr.NewType("RENDER", new(500))
	ErrProcess    = exerr.NewType("PROCESS", new(500))
	// a call to an external service (WebDAV, SCN, YouTube, LLM) failed
	ErrExternal = exerr.NewType("EXTERNAL", new(502))
)
