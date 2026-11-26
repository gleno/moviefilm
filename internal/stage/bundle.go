package stage

import (
	"context"
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/script"
)

//go:embed runtime/stage.tsx
var runtimeSource string

var ownLibraries = []string{"react@19", "react-dom@19"}

var importedAsDataAddress = map[string]api.Loader{
	".png":   api.LoaderDataURL,
	".jpg":   api.LoaderDataURL,
	".jpeg":  api.LoaderDataURL,
	".gif":   api.LoaderDataURL,
	".webp":  api.LoaderDataURL,
	".svg":   api.LoaderDataURL,
	".woff2": api.LoaderDataURL,
	".glb":   api.LoaderDataURL,
}

const entryName = "moviefilm-entry.tsx"

type _Bundle struct {
	code    string
	sources []string
}

func BundleTemplates(ctx context.Context, loaded script.Script) ([]string, error) {
	bundle, err := bundleTemplates(ctx, loaded)
	if err != nil {
		return nil, err
	}
	if err := checkTemplateExports(loaded); err != nil {
		return nil, err
	}
	return bundle.sources, nil
}

func checkTemplateExports(loaded script.Script) error {
	workshop := loaded.Workshop()
	for _, name := range slices.Sorted(maps.Keys(loaded.Templates)) {
		template := loaded.Templates[name]
		built := api.Build(api.BuildOptions{
			AbsWorkingDir: workshop,
			Metafile:      true,
			EntryPoints:   []string{template.Jsx},
			Bundle:        false,
			Format:        api.FormatESModule,
			JSX:           api.JSXAutomatic,
			LogLevel:      api.LogLevelSilent,
		})
		if len(built.Errors) > 0 {
			return fault.Errorf("templates.%s: %s", name, strings.Join(describe(built.Errors), "; "))
		}
		var meta struct {
			Outputs map[string]struct {
				Exports []string `json:"exports"`
			} `json:"outputs"`
		}
		if err := json.Unmarshal([]byte(built.Metafile), &meta); err != nil {
			return fault.Wrap(err, "stage: reading template exports")
		}
		for _, output := range meta.Outputs {
			if len(output.Exports) != 1 {
				return fault.Errorf("templates.%s: exports %d symbols (%v); it must export exactly one component", name, len(output.Exports), output.Exports)
			}
		}
	}
	return nil
}

func bundleTemplates(ctx context.Context, loaded script.Script) (_Bundle, error) {
	workshop := loaded.Workshop()
	if err := installLibraries(ctx, workshop, librariesOf(loaded)); err != nil {
		return _Bundle{}, err
	}
	if err := os.WriteFile(filepath.Join(workshop, "stage.tsx"), []byte(runtimeSource), 0o644); err != nil {
		return _Bundle{}, fault.Wrap(err, "stage: writing the runtime")
	}
	built := api.Build(api.BuildOptions{
		AbsWorkingDir: workshop,
		Metafile:      true,
		Stdin:         &api.StdinOptions{Contents: writeEntry(loaded.Templates), ResolveDir: workshop, Loader: api.LoaderTSX, Sourcefile: entryName},
		Bundle:        true,
		Loader:        importedAsDataAddress,
		Format:        api.FormatIIFE,
		Platform:      api.PlatformBrowser,
		JSX:           api.JSXAutomatic,
		NodePaths:     []string{filepath.Join(workshop, "node_modules")},
		Define:        map[string]string{"process.env.NODE_ENV": `"production"`},
		LogLevel:      api.LogLevelSilent,
	})
	if len(built.Errors) > 0 {
		return _Bundle{}, fault.Errorf("stage: bundling the templates:\n  %s", strings.Join(describe(built.Errors), "\n  "))
	}
	sources, err := readSources(built.Metafile, workshop)
	return _Bundle{code: string(built.OutputFiles[0].Contents), sources: sources}, err
}

func readSources(metafile string, workshop string) ([]string, error) {
	var bundled struct {
		Inputs map[string]jsontext.Value `json:"inputs"`
	}
	if err := json.Unmarshal([]byte(metafile), &bundled); err != nil {
		return nil, fault.Wrap(err, "stage: reading what was bundled")
	}
	var sources []string
	for input := range bundled.Inputs {
		path := input
		if !filepath.IsAbs(path) {
			path = filepath.Join(workshop, path)
		}
		if input == entryName || strings.HasPrefix(path, workshop+string(filepath.Separator)) {
			continue
		}
		sources = append(sources, path)
	}
	slices.Sort(sources)
	return sources, nil
}

func writeEntry(templates map[string]script.Template) string {
	var entry strings.Builder
	entry.WriteString("import { startStage } from \"./stage\";\n")
	names := slices.Sorted(maps.Keys(templates))
	for index, name := range names {
		fmt.Fprintf(&entry, "import * as template%d from %q;\n", index, templates[name].Jsx)
	}
	entry.WriteString("const modules = {")
	for index, name := range names {
		fmt.Fprintf(&entry, "%q: template%d, ", name, index)
	}
	entry.WriteString("};\n")
	entry.WriteString("const existing = (window as unknown as { moviefilm?: { handoff?: () => unknown } }).moviefilm;\n")
	entry.WriteString("const handoff = existing?.handoff ? existing.handoff() : undefined;\n")
	entry.WriteString("startStage(modules, handoff as never);\n")
	return entry.String()
}

func describe(messages []api.Message) []string {
	var described []string
	for _, message := range messages {
		if message.Location == nil {
			described = append(described, message.Text)
			continue
		}
		described = append(described, fmt.Sprintf("%s:%d: %s", message.Location.File, message.Location.Line, message.Text))
	}
	return described
}

func librariesOf(loaded script.Script) []string {
	libraries := slices.Clone(ownLibraries)
	for _, template := range loaded.Templates {
		libraries = append(libraries, template.Libraries...)
	}
	slices.Sort(libraries)
	return slices.Compact(libraries)
}

func installLibraries(ctx context.Context, workshop string, libraries []string) error {
	installed := filepath.Join(workshop, "libraries.txt")
	wanted := strings.Join(libraries, "\n")
	if written, err := os.ReadFile(installed); err == nil && string(written) == wanted {
		return nil
	}
	if err := os.MkdirAll(workshop, 0o755); err != nil {
		return fault.Wrap(err, "stage: making the workshop")
	}
	arguments := append([]string{"install", "--prefix", workshop, "--no-audit", "--no-fund", "--loglevel=error"}, libraries...)
	if complaints, err := exec.CommandContext(ctx, "npm", arguments...).CombinedOutput(); err != nil {
		return fault.Wrapf(err, "stage: installing the libraries: %s", complaints)
	}
	return fault.Wrap(os.WriteFile(installed, []byte(wanted), 0o644), "stage: noting the installed libraries")
}
