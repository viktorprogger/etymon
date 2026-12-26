package analysis

import (
	"sort"
	"testing"
)

// TestDependencyRecorderResolutionCapabilities proves that every extended
// ResolutionLookup capability implemented by dependencyRecorder contributes the
// symbol it consults to the recorded dependency set.
//
// Each capability runs on a fresh recorder with a distinct probe name that no
// other path records. The test therefore fails if any recorder method stops
// recording: the corresponding probe would be absent from deps instead of
// being masked by another method that records the same name.
func TestDependencyRecorderResolutionCapabilities(t *testing.T) {
	t.Parallel()

	cases := []struct {
		capability string
		want       string
		consult    func(ResolutionLookup)
	}{
		{
			capability: "MethodReturnType",
			want:       "App\\MethodReturnProbe",
			consult:    func(l ResolutionLookup) { l.MethodReturnType("App\\MethodReturnProbe", "run") },
		},
		{
			capability: "PropertyType",
			want:       "App\\PropertyTypeProbe",
			consult:    func(l ResolutionLookup) { l.PropertyType("App\\PropertyTypeProbe", "value") },
		},
		{
			capability: "FunctionReturnType",
			want:       "App\\FunctionReturnProbe",
			consult:    func(l ResolutionLookup) { l.FunctionReturnType("App\\FunctionReturnProbe") },
		},
		{
			capability: "HasMethod",
			want:       "App\\HasMethodProbe",
			consult:    func(l ResolutionLookup) { l.HasMethod("App\\HasMethodProbe", "run") },
		},
		{
			capability: "HasProperty",
			want:       "App\\HasPropertyProbe",
			consult:    func(l ResolutionLookup) { l.HasProperty("App\\HasPropertyProbe", "value") },
		},
		{
			capability: "ParentClass",
			want:       "App\\ParentClassProbe",
			consult:    func(l ResolutionLookup) { l.ParentClass("App\\ParentClassProbe") },
		},
		{
			capability: "Ancestors",
			want:       "App\\AncestorsProbe",
			consult:    func(l ResolutionLookup) { l.Ancestors("App\\AncestorsProbe") },
		},
		{
			capability: "TemplateParamsOf",
			want:       "App\\TemplateParamsProbe::method",
			consult:    func(l ResolutionLookup) { l.TemplateParamsOf("App\\TemplateParamsProbe::method") },
		},
		{
			capability: "TemplateArgsOf",
			want:       "App\\TemplateArgsProbe",
			consult:    func(l ResolutionLookup) { l.TemplateArgsOf("App\\TemplateArgsProbe") },
		},
		{
			capability: "ParamTypesOf",
			want:       "App\\ParamTypesProbe::method",
			consult:    func(l ResolutionLookup) { l.ParamTypesOf("App\\ParamTypesProbe::method") },
		},
		{
			capability: "MethodOwner",
			want:       "App\\MethodOwnerProbe",
			consult:    func(l ResolutionLookup) { l.MethodOwner("App\\MethodOwnerProbe", "run") },
		},
		{
			capability: "PropertyOwner",
			want:       "App\\PropertyOwnerProbe",
			consult:    func(l ResolutionLookup) { l.PropertyOwner("App\\PropertyOwnerProbe", "value") },
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.capability, func(t *testing.T) {
			t.Parallel()

			recorder := &dependencyRecorder{deps: make(map[string]struct{})}
			var lookup ResolutionLookup = recorder
			tc.consult(lookup)

			if _, ok := recorder.deps[tc.want]; !ok {
				t.Fatalf("%s did not record %q; recorded dependencies: %v", tc.capability, tc.want, sortedDepNames(recorder.deps))
			}
		})
	}
}

func sortedDepNames(deps map[string]struct{}) []string {
	names := make([]string, 0, len(deps))
	for name := range deps {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
