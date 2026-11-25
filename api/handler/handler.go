package handler

import (
	"yotto/application"
)

type Handler struct {
	app *application.Application
}

func New(app *application.Application) Handler {
	return Handler{app: app}
}
