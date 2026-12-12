package logging

import (
	"cmp"
	"log/slog"
	"path"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
)

const (
	functionNameKey = "code.function.name"
	filePathKey     = "code.file.path"
	lineNumberKey   = "code.line.number"
	// mainPackage is the package name that the runtime gives to the functions of the main package.
	mainPackage = "main"
	testSuffix  = "_test"
	// testBinarySuffix ends the path of the main package of a test binary.
	testBinarySuffix = ".test"
)

// module is a module of the build: the main module, whose files are named relative to its root, or a dependency,
// whose files are named in module form, path@version.
type module struct {
	path    string
	version string
	main    bool
}

// locator names the code location of a program counter with paths that never depend on where the build ran.
type locator struct {
	// modules holds the modules of the build, the longest path first.
	modules []module
	// mainDirectory is the directory of the main package inside the main module, or of the tested package in a test binary.
	mainDirectory string
}

// newLocator reads the modules of the build. Without build information, every file is named by its package path.
func newLocator() *locator {
	l := &locator{}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return l
	}
	l.modules = append(l.modules, module{path: info.Main.Path, main: true})
	l.mainDirectory = strings.TrimPrefix(strings.TrimSuffix(strings.TrimPrefix(info.Path, info.Main.Path), testBinarySuffix), "/")
	for _, dependency := range info.Deps {
		version := dependency.Version
		if dependency.Replace != nil {
			version = dependency.Replace.Version
		}
		l.modules = append(l.modules, module{path: dependency.Path, version: version})
	}
	slices.SortFunc(l.modules, func(a, b module) int { return cmp.Compare(len(b.path), len(a.path)) })
	return l
}

// attributes returns the function, file and line of the program counter, or nothing when the runtime knows none.
func (l *locator) attributes(pc uintptr) []slog.Attr {
	frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	if frame.Function == "" {
		return nil
	}
	return []slog.Attr{
		slog.String(functionNameKey, frame.Function),
		slog.String(filePathKey, l.filePath(frame.Function, frame.File)),
		slog.Int(lineNumberKey, frame.Line),
	}
}

// filePath names the file of a function: relative to the root of the main module, in module form for a dependency,
// and by its package path for the standard library.
func (l *locator) filePath(function, file string) string {
	base := path.Base(file)
	if strings.HasPrefix(function, mainPackage+".") {
		return path.Join(l.mainDirectory, base)
	}
	for _, m := range l.modules {
		rest, ok := strings.CutPrefix(function, m.path)
		if !ok || (!strings.HasPrefix(rest, ".") && !strings.HasPrefix(rest, "/")) {
			continue
		}
		directory := ""
		if subpackage, ok := strings.CutPrefix(rest, "/"); ok {
			directory = packageDirectory(subpackage)
		}
		if m.main {
			return path.Join(directory, base)
		}
		root := m.path
		if m.version != "" {
			root += "@" + m.version
		}
		return path.Join(root, directory, base)
	}
	return path.Join(packageDirectory(function), base)
}

// packageDirectory returns the package path that starts a function name, without the suffix of an external test package.
func packageDirectory(function string) string {
	name := function
	slash := strings.LastIndex(name, "/")
	if dot := strings.Index(name[slash+1:], "."); dot >= 0 {
		name = name[:slash+1+dot]
	}
	return strings.TrimSuffix(name, testSuffix)
}
