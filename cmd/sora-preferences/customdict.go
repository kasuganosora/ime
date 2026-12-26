//go:build linux

package main

import ime "github.com/kasuganosora/ime/core"

const (
	DefaultCustomWordWeight = ime.DefaultCustomWordWeight
	CustomWeightTop         = ime.CustomWeightTop
	CustomWeightHigh        = ime.CustomWeightHigh
	CustomWeightNormal      = ime.CustomWeightNormal
	CustomWeightLow         = ime.CustomWeightLow
)

type CustomDictEntry = ime.CustomDictEntry

var (
	NextCustomWeightPreset  = ime.NextCustomWeightPreset
	FormatCustomWeightLabel = ime.FormatCustomWeightLabel
	CustomDictPath          = ime.CustomDictPath
	ResolveCustomPinyin     = ime.ResolveCustomPinyin
	ValidateCustomDictEntry = ime.ValidateCustomDictEntry
	ParseCustomDictEntries  = ime.ParseCustomDictEntries
	LoadCustomDictEntries   = ime.LoadCustomDictEntries
	FormatCustomDictYAML    = ime.FormatCustomDictYAML
	SaveCustomDictEntries   = ime.SaveCustomDictEntries
	FilterCustomDictEntries = ime.FilterCustomDictEntries
	InspectUserDictSummary  = ime.InspectUserDictSummary
)
