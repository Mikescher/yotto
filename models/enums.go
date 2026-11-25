package models

//go:generate go run ../_gen/enum-generate.go -- enums_gen.go

type AccountRole string //@enum:type

const (
	AccountRoleAdmin  AccountRole = "admin"
	AccountRoleViewer AccountRole = "viewer"
)

type EventType string //@enum:type

const (
	EventAccountCreated       EventType = "account.created"
	EventAccountPasswordReset EventType = "account.password_reset"
	EventSettingChanged       EventType = "setting.changed"
)
