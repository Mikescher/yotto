package models

import "git.blackforestbytes.com/BlackForestBytes/goext/rext"

//go:generate go run ../_gen/id-generate.go -- ids_gen.go

// EntityID is implemented by all generated CharsetIDs (ids_gen.go).
type EntityID interface {
	Valid() error
	String() string
	Prefix() string
	Raw() string
	CheckString() string
	IsZero() bool
	Regex() rext.Regex
}

type AccountID string //@csid:type [ACC]

type EventID string //@csid:type [EVT]

type PlaylistID string //@csid:type [PLY]

type VideoID string //@csid:type [VID]

type JobID string //@csid:type [JOB]

type ConnectionID string //@csid:type [CON]

type PresetID string //@csid:type [YTP]

type DownloadTaskID string //@csid:type [DLT]

type DedupDecisionID string //@csid:type [DDC]
