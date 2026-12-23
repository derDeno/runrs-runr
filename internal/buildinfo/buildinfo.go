package buildinfo

import "runtime/debug"

// Set by the Go linker in release and container builds.
var Version = "devel"
var Revision string

type Info struct {
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"`
}

func Current() Info {
	info := Info{Version: Version, Revision: Revision}
	if info.Revision == "" {
		if build, ok := debug.ReadBuildInfo(); ok {
			var modified bool
			for _, setting := range build.Settings {
				switch setting.Key {
				case "vcs.revision":
					info.Revision = setting.Value
				case "vcs.modified":
					modified = setting.Value == "true"
				}
			}
			if modified && info.Revision != "" {
				info.Revision += "-dirty"
			}
		}
	}
	return info
}

func (i Info) String() string {
	if i.Version == "" {
		i.Version = "unknown"
	}
	if i.Revision == "" {
		return i.Version
	}
	return i.Version + " (commit " + i.Revision + ")"
}
