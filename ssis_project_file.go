package gosmo

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// ssis_project_file.go reads a project deployment file (.ispac) without a
// server: a zip holding a manifest, the project's parameters and its packages.

// SSISProjectFile describes a project deployment file.
type SSISProjectFile struct {
	Name        string
	Description string
	Version     string // major.minor.build

	// ProtectionLevel is how the project's sensitive values were saved, as the
	// manifest spells it. The catalog cannot read ones encrypted with a
	// password or a user's key.
	ProtectionLevel string

	Packages   []SSISProjectFilePackage
	Parameters []SSISProjectFileParameter // the project's own
}

// SSISProjectFilePackage is a package in a project deployment file.
type SSISProjectFilePackage struct {
	Name       string // with its .dtsx
	EntryPoint bool
	Parameters []SSISProjectFileParameter
}

// SSISProjectFileParameter is a parameter in a project deployment file. It
// has no value: a sensitive one's may be in the file.
type SSISProjectFileParameter struct {
	Name      string
	Required  bool
	Sensitive bool
}

// ssisMaxPart bounds what is read of the manifest and the parameters, which a
// damaged or hostile file could make expand without end.
const ssisMaxPart = 64 << 20

type ssisXMLProperty struct {
	Name  string `xml:"Name,attr"`
	Value string `xml:",chardata"`
}

type ssisXMLParameter struct {
	Name       string            `xml:"Name,attr"`
	Properties []ssisXMLProperty `xml:"Properties>Property"`
}

func ssisXMLValue(props []ssisXMLProperty, name string) string {
	for _, p := range props {
		if p.Name == name {
			return strings.TrimSpace(p.Value)
		}
	}
	return ""
}

func ssisFileParameters(ps []ssisXMLParameter) []SSISProjectFileParameter {
	var out []SSISProjectFileParameter
	for _, p := range ps {
		out = append(out, SSISProjectFileParameter{Name: p.Name,
			Required: ssisXMLValue(p.Properties, "Required") == "1", Sensitive: ssisXMLValue(p.Properties, "Sensitive") == "1"})
	}
	return out
}

// ParseSSISProject reads a project deployment file's content. The name it
// finds is the one SSISFolder.DeployProject needs.
func ParseSSISProject(ispac []byte) (*SSISProjectFile, error) {
	const what = "gosmo: read an SSIS project file"
	z, err := zip.NewReader(bytes.NewReader(ispac), int64(len(ispac)))
	if err != nil {
		return nil, invalidf("%s: not a project deployment file: %w", what, err)
	}
	part := func(name string, into any) (bool, error) {
		for _, f := range z.File {
			if f.Name != name {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return true, err
			}
			defer r.Close()
			return true, xml.NewDecoder(io.LimitReader(r, ssisMaxPart)).Decode(into)
		}
		return false, nil
	}
	var manifest struct {
		XMLName         xml.Name          `xml:"Project"`
		ProtectionLevel string            `xml:"ProtectionLevel,attr"`
		Properties      []ssisXMLProperty `xml:"Properties>Property"`
		Packages        []struct {
			Name       string `xml:"Name,attr"`
			EntryPoint string `xml:"EntryPoint,attr"`
		} `xml:"Packages>Package"`
		MetaData []struct {
			Name       string             `xml:"Name,attr"`
			Parameters []ssisXMLParameter `xml:"Parameters>Parameter"`
		} `xml:"DeploymentInfo>PackageInfo>PackageMetaData"`
	}
	found, err := part("@Project.manifest", &manifest)
	if err != nil {
		return nil, invalidf("%s: the manifest: %w", what, err)
	}
	if !found {
		return nil, invalidf("%s: it has no manifest", what)
	}
	p := &SSISProjectFile{
		Name:        ssisXMLValue(manifest.Properties, "Name"),
		Description: ssisXMLValue(manifest.Properties, "Description"),
		Version: fmt.Sprintf("%s.%s.%s", ssisXMLValue(manifest.Properties, "VersionMajor"),
			ssisXMLValue(manifest.Properties, "VersionMinor"), ssisXMLValue(manifest.Properties, "VersionBuild")),
		ProtectionLevel: manifest.ProtectionLevel,
	}
	if p.Name == "" {
		return nil, invalidf("%s: the manifest names no project", what)
	}
	var params struct {
		Parameters []ssisXMLParameter `xml:"Parameter"`
	}
	if _, err := part("Project.params", &params); err != nil {
		return nil, invalidf("%s: the project's parameters: %w", what, err)
	}
	p.Parameters = ssisFileParameters(params.Parameters)
	for _, k := range manifest.Packages {
		pkg := SSISProjectFilePackage{Name: k.Name, EntryPoint: k.EntryPoint == "1"}
		if name, err := url.PathUnescape(k.Name); err == nil {
			pkg.Name = name // the manifest escapes a name as the zip part it is
		}
		for _, m := range manifest.MetaData {
			if m.Name == k.Name {
				pkg.Parameters = ssisFileParameters(m.Parameters)
			}
		}
		p.Packages = append(p.Packages, pkg)
	}
	return p, nil
}
