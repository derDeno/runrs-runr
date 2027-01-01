package cache

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"

	api "github.com/derDeno/runrs-runr/internal/cacheapi"
)

var (
	npmName  = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
	pyName   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]*$`)
	semver   = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.-]+)?(\+[A-Za-z0-9.-]+)?$`)
	hash256  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	toolPath = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+/-]*$`)
	aptIndex = regexp.MustCompile(`^(archive|security|ports)/dists/(jammy|noble)(-updates|-security|-backports)?/(InRelease|(main|universe|restricted|multiverse)/binary-(amd64|arm64)/(by-hash/SHA256/[0-9a-f]{64}))$`)
	aptDeb   = regexp.MustCompile(`^(archive|security|ports)/pool/(main|universe|restricted|multiverse)/[a-z0-9+.-]+/[a-z0-9+.-]+/([a-z0-9+.-]+)_([A-Za-z0-9.+~:-]+)_(amd64|arm64|all)\.deb$`)
)

var aptHosts = map[string]string{
	"archive":  "https://archive.ubuntu.com/ubuntu/",
	"security": "https://security.ubuntu.com/ubuntu/",
	"ports":    "https://ports.ubuntu.com/ubuntu-ports/",
}
var toolHosts = map[string]string{
	"flutter": "https://storage.googleapis.com/flutter_infra_release/releases/",
	"android": "https://dl.google.com/android/repository/",
	"maven":   "https://repo.maven.apache.org/maven2/",
	"gradle":  "https://downloads.gradle.org/distributions/",
}

func validCatalog(source string, entries map[string]string) bool {
	if source == "playwright" {
		return entries == nil
	}
	if len(entries) == 0 {
		return false
	}
	for key, value := range entries {
		if len(key) > 512 || strings.Contains(key, "..") {
			return false
		}
		switch source {
		case "npm":
			if !npmName.MatchString(key) || value != "" {
				return false
			}
		case "pypi":
			if !pyName.MatchString(key) || value != "" {
				return false
			}
		case "apt":
			if (key != "jammy" && key != "noble") || value != "" {
				return false
			}
		case "node":
			if !semver.MatchString(key) || value != "" {
				return false
			}
		default:
			if !toolPath.MatchString(key) || path.Clean(key) != key || !hash256.MatchString(value) {
				return false
			}
		}
	}
	return true
}

var unsupported = errors.New("unsupported public artifact")

func (s *Store) resolve(p string) (api.Object, error) {
	if s.source == "playwright" {
		return parse(p)
	}
	if len(p) > 1024 || strings.Contains(p, "..") || strings.ContainsAny(p, "?#%\\") {
		return api.Object{}, unsupported
	}
	o := api.Object{ID: api.SourceKey(s.source, p), Path: p}
	switch s.source {
	case "npm":
		name, tar, has := strings.Cut(p, "/-/")
		if _, ok := s.entries[name]; !ok {
			return o, unsupported
		}
		o.Package = name
		o.Index = !has
		if has {
			ver, ok := strings.CutPrefix(tar, path.Base(name)+"-")
			ver, ext := strings.CutSuffix(ver, ".tgz")
			if !ok || !ext || !semver.MatchString(ver) {
				return o, unsupported
			}
			o.Version = ver
		}
		o.Origin = "https://registry.npmjs.org/" + p
	case "pypi":
		fields := strings.Split(p, "/")
		if len(fields) != 3 {
			return o, unsupported
		}
		o.Package = fields[1]
		if _, ok := s.entries[o.Package]; !ok {
			return o, unsupported
		}
		switch fields[0] {
		case "simple":
			if fields[2] != "" {
				return o, unsupported
			}
			o.Index = true
			o.Origin = "https://pypi.org/" + p
		case "files":
			if !fileName.MatchString(fields[2]) {
				return o, unsupported
			}
			// The full URL and hash come from the public Simple API, never the caller.
			if parts := strings.Split(fields[2], "-"); len(parts) >= 5 && strings.HasSuffix(fields[2], ".whl") {
				o.Version = parts[1]
				o.Platform = strings.TrimSuffix(parts[len(parts)-1], ".whl")
			}
		default:
			return o, unsupported
		}
	case "apt":
		host, suffix, _ := strings.Cut(p, "/")
		o.Origin = aptHosts[host] + suffix
		o.Platform = "linux-amd64"
		if host == "ports" {
			o.Platform = "linux-arm64"
		}
		if m := aptIndex.FindStringSubmatch(p); m != nil {
			if _, ok := s.entries[m[2]]; !ok {
				return o, unsupported
			}
			if (host == "security" && m[3] != "-security") || (m[6] != "" && "linux-"+m[6] != o.Platform) {
				return o, unsupported
			}
			o.Package = m[2] + m[3]
			o.Index = !strings.Contains(p, "/by-hash/")
		} else if m := aptDeb.FindStringSubmatch(p); m != nil {
			if m[5] != "all" && "linux-"+m[5] != o.Platform {
				return o, unsupported
			}
			o.Package = m[3]
			o.Version = m[4]
		} else {
			return o, unsupported
		}
	case "node":
		o.Package = "node"
		o.Origin = "https://nodejs.org/" + p
		if p == "dist/index.json" {
			o.Index = true
			break
		}
		fields := strings.Split(p, "/")
		if len(fields) != 3 || fields[0] != "dist" || !strings.HasPrefix(fields[1], "v") {
			return o, unsupported
		}
		o.Version = fields[1][1:]
		if _, ok := s.entries[o.Version]; !ok {
			return o, unsupported
		}
		switch fields[2] {
		case "SHASUMS256.txt":
			o.Index = true
		case "node-" + fields[1] + "-linux-x64.tar.gz":
			o.Platform = "linux-amd64"
		case "node-" + fields[1] + "-linux-arm64.tar.gz":
			o.Platform = "linux-arm64"
		default:
			return o, unsupported
		}
	default:
		if s.entries[p] == "" || toolHosts[s.source] == "" {
			return o, unsupported
		}
		o.Package = path.Base(p)
		o.Origin = toolHosts[s.source] + p
	}
	return o, nil
}

func allowedPublic(u *url.URL) bool {
	if u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	for _, prefix := range toolHosts {
		if strings.HasPrefix(u.String(), prefix) {
			return true
		}
	}
	for _, prefix := range aptHosts {
		if strings.HasPrefix(u.String(), prefix) {
			return true
		}
	}
	switch u.Host {
	case "registry.npmjs.org":
		return true
	case "pypi.org":
		return strings.HasPrefix(u.Path, "/simple/")
	case "files.pythonhosted.org":
		return strings.HasPrefix(u.Path, "/packages/")
	case "nodejs.org":
		return strings.HasPrefix(u.Path, "/dist/")
	}
	return false
}
