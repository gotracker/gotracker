package command

import (
	"fmt"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

var (
	libListFieldName     bool = true
	libListFieldHomepage bool = true
	libListFieldPackage  bool = false
	libListFieldLicense  bool = true
)

type libraryInfo struct {
	Name     string
	Package  string
	Homepage string
	License  string
}

var libraryMetadata = map[string]libraryInfo{
	"github.com/Masterminds/semver":        {Name: "SemVer", License: "MIT"},
	"github.com/cheggaaa/pb":               {Name: "pb", License: "BSD-3-Clause"},
	"github.com/clipperhouse/uax29/v2":     {Name: "uax29", License: "MIT", Homepage: "https://github.com/clipperhouse/uax29"},
	"github.com/cpuguy83/go-md2man/v2":     {Name: "go-md2man", License: "MIT", Homepage: "https://github.com/cpuguy83/go-md2man"},
	"github.com/gotracker/goaudiofile":     {Name: "goaudiofile", License: "Unlicense"},
	"github.com/gotracker/opl2":            {Name: "OPL2", License: "GPL-2.0"},
	"github.com/gotracker/playback":        {Name: "Playback", License: "Unlicense OR MIT"},
	"github.com/hashicorp/go-envparse":     {Name: "go-envparse", License: "MPL-2.0"},
	"github.com/heucuva/comparison":        {Name: "comparison", License: "Unlicense"},
	"github.com/heucuva/go-directsound":    {Name: "go-directsound", License: "Unlicense"},
	"github.com/heucuva/go-win32":          {Name: "go-win32", License: "Unlicense"},
	"github.com/heucuva/go-winmm":          {Name: "go-winmm", License: "Unlicense"},
	"github.com/heucuva/optional":          {Name: "optional", License: "Unlicense"},
	"github.com/hypebeast/go-osc":          {Name: "go-osc", License: "MIT"},
	"github.com/icza/bitio":                {Name: "bitio", License: "Apache-2.0"},
	"github.com/inconshreveable/mousetrap": {Name: "mousetrap", License: "Apache-2.0"},
	"github.com/jfreymuth/pulse":           {Name: "pulse", License: "MIT"},
	"github.com/mattn/go-runewidth":        {Name: "go-runewidth", License: "MIT"},
	"github.com/mewkiz/flac":               {Name: "flac", License: "Unlicense"},
	"github.com/mewkiz/pkg":                {Name: "mewkiz/pkg", License: "Unlicense"},
	"github.com/mewpkg/term":               {Name: "mewpkg/term", License: "Unlicense"},
	"github.com/russross/blackfriday/v2":   {Name: "Blackfriday", License: "BSD-2-Clause", Homepage: "https://github.com/russross/blackfriday"},
	"github.com/spf13/cobra":               {Name: "Cobra", License: "Apache-2.0"},
	"github.com/spf13/pflag":               {Name: "pflag", License: "BSD-3-Clause"},
	"go.yaml.in/yaml/v3":                   {Name: "YAML v3", License: "Apache-2.0 AND MIT", Homepage: "https://github.com/yaml/go-yaml"},
	"golang.org/x/exp":                     {Name: "x/exp", License: "BSD-3-Clause", Homepage: "https://go.googlesource.com/exp"},
	"golang.org/x/sys":                     {Name: "x/sys", License: "BSD-3-Clause", Homepage: "https://go.googlesource.com/sys"},
	"gonum.org/v1/gonum":                   {Name: "Gonum", License: "BSD-3-Clause", Homepage: "https://www.gonum.org"},
	"gopkg.in/yaml.v2":                     {Name: "YAML v2", License: "Apache-2.0 AND MIT", Homepage: "https://github.com/go-yaml/yaml"},
}

func linkedLibraries(deps []*debug.Module) []libraryInfo {
	libraries := make([]libraryInfo, 0, len(deps))
	for _, dep := range deps {
		if dep.Replace != nil && dep.Replace.Version != "" {
			dep = dep.Replace
		}

		lib, known := libraryMetadata[dep.Path]
		if !known {
			lib.Name = dep.Path
			lib.License = "Unknown"
			lib.Homepage = "https://pkg.go.dev/" + dep.Path
		} else if lib.Homepage == "" {
			lib.Homepage = "https://" + dep.Path
		}

		lib.Package = dep.Path
		libraries = append(libraries, lib)
	}

	slices.SortFunc(libraries, func(left, right libraryInfo) int {
		return strings.Compare(left.Name, right.Name)
	})

	return libraries
}

var librariesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the Go modules linked into this build of Gotracker",
	RunE: func(cmd *cobra.Command, args []string) error {
		var fields []string
		if libListFieldName {
			fields = append(fields, "Name")
		}

		if libListFieldPackage {
			fields = append(fields, "Package")
		}

		if libListFieldHomepage {
			fields = append(fields, "Homepage")
		}

		if libListFieldLicense {
			fields = append(fields, "License")
		}

		if len(fields) == 0 {
			return nil
		}

		build, ok := debug.ReadBuildInfo()
		if !ok {
			return fmt.Errorf("Go build information is unavailable")
		}

		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 8, 0, '\t', 0)
		fmt.Fprintln(tw, strings.Join(fields, "\t"))
		for _, lib := range linkedLibraries(build.Deps) {
			v := reflect.ValueOf(lib)

			for i, field := range fields {
				if i != 0 {
					fmt.Fprint(tw, "\t")
				}
				vf := v.FieldByName(field)
				fmt.Fprint(tw, vf.Interface())
			}

			fmt.Fprintln(tw)
		}

		return tw.Flush()
	},
}

func init() {
	if flags := librariesListCmd.Flags(); flags != nil {
		flags.BoolVarP(&libListFieldName, "name", "n", libListFieldName, "display library name")
		flags.BoolVarP(&libListFieldHomepage, "homepage", "H", libListFieldHomepage, "display library homepage URL")
		flags.BoolVarP(&libListFieldPackage, "package", "p", libListFieldPackage, "display library package")
		flags.BoolVarP(&libListFieldLicense, "license", "l", libListFieldLicense, "display library license type")
	}

	librariesCmd.AddCommand(librariesListCmd)
}
