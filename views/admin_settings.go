package views

import (
	"strconv"

	"github.com/a-h/templ"

	"yotto/models"
	"yotto/services/jobs"
	"yotto/services/ordersync"
	"yotto/services/settings"
)

type SettingField struct {
	settings.Field
	Value string
}

func (f SettingField) InputName() string {
	return "s." + string(f.Key)
}

func (f SettingField) ID() string {
	return "set-" + string(f.Key)
}

type SettingsSection struct {
	Name   string
	Fields []SettingField
}

type ScheduleRow struct {
	jobs.ScheduleInfo
	// form values (differ from the stored ones after a failed validation)
	CronInput    string
	EnabledInput bool
}

func (s ScheduleRow) cronName() string    { return "c." + s.Key }
func (s ScheduleRow) enabledName() string { return "e." + s.Key }
func (s ScheduleRow) id() string          { return "sch-" + s.Key }

type AdminSettingsData struct {
	Sections  []SettingsSection
	Schedules []ScheduleRow
	Flash     string
	Error     string
	// ForceDryRun: the config forces dry-run regardless of the setting (dev namespaces)
	ForceDryRun bool
	Namespace   string

	// OrderSection is the section the SSH key box follows
	OrderSection  string
	OrderKey      *ordersync.KeyInfo
	OrderKeyError string
}

func isDryRun(f SettingField) bool {
	return f.Key == models.SettingDryRun
}

func isBool(f SettingField) bool {
	return f.Kind == settings.KindBool
}

func isInt(f SettingField) bool {
	return f.Kind == settings.KindInt
}

func isSelect(f SettingField) bool {
	return f.Kind == settings.KindSelect
}

func maxAttr(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func sectionAttrs(sec SettingsSection, d AdminSettingsData) templ.Attributes {
	if sec.Name == d.OrderSection {
		return templ.Attributes{"id": "order-repo"}
	}
	return templ.Attributes{}
}
