package main

import (
	"os"

	"github.com/origin-realm/origin/worldpack/oh/resident"
)

func residentScopeNotReparse(info os.FileInfo) bool { return resident.ScopeNotReparse(info) }

func openResidentScopeConfig(path string) (*os.File, error) { return resident.OpenScopeFile(path) }
