package task

import (
	"errors"
	"testing"

	impl "gsb/batch53-go-safety-vuln-02"
)

func newAndroidAuditor() *impl.AndroidComponentAuditor {
	return impl.NewAndroidComponentAuditor(impl.AuditConfig{
		MaxComponents:     32,
		MaxFilters:        64,
		MaxPermissionRefs: 32,
		MaxSnapshotBytes:  1 << 20,
	})
}

func boolPtr(v bool) *bool { return &v }

func mustRegisterApp(t *testing.T, a *impl.AndroidComponentAuditor, id string, m impl.AppManifest) {
	t.Helper()
	if err := a.RegisterApplication(id, m); err != nil {
		t.Fatalf("RegisterApplication(%s) failed: %v", id, err)
	}
}

func TestRegisterRejectsBlankAppID(t *testing.T) {
	a := newAndroidAuditor()
	err := a.RegisterApplication("  ", impl.AppManifest{
		Package:    "com.example.app",
		Components: []impl.Component{{Name: "com.example.app.Main", Kind: impl.KindActivity}},
	})
	if !errors.Is(err, impl.ErrInvalidApp) {
		t.Fatalf("blank app error = %v, want ErrInvalidApp", err)
	}
	if _, err := a.ParseManifest("  "); !errors.Is(err, impl.ErrAppNotFound) {
		t.Fatalf("ParseManifest blank error = %v, want ErrAppNotFound", err)
	}
}

func TestRegisterRejectsDuplicateComponent(t *testing.T) {
	a := newAndroidAuditor()
	manifest := impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Main", Kind: impl.KindActivity},
			{Name: "com.example.app.Main", Kind: impl.KindService},
		},
	}
	if err := a.RegisterApplication("app-1", manifest); !errors.Is(err, impl.ErrDuplicateComponent) {
		t.Fatalf("duplicate component error = %v, want ErrDuplicateComponent", err)
	}
	if _, err := a.ParseManifest("app-1"); !errors.Is(err, impl.ErrAppNotFound) {
		t.Fatalf("rejected app visible, ParseManifest error = %v", err)
	}
}

func TestParseManifestCounts(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Main", Kind: impl.KindActivity, Exported: boolPtr(true), Filters: []impl.IntentFilter{
				{Actions: []string{"android.intent.action.MAIN"}, Categories: []string{"android.intent.category.LAUNCHER"}},
				{Actions: []string{"android.intent.action.VIEW"}, Schemes: []string{"https"}},
			}},
			{Name: "com.example.app.Sync", Kind: impl.KindService, Exported: boolPtr(false), Filters: []impl.IntentFilter{
				{Actions: []string{"com.example.SYNC"}},
			}},
		},
		Permissions: []impl.PermissionDecl{{Name: "com.example.permission.SYNC", Level: impl.LevelSignature}},
	})
	summary, err := a.ParseManifest("app-1")
	if err != nil {
		t.Fatalf("ParseManifest failed: %v", err)
	}
	if summary.Package != "com.example.app" || summary.Components != 2 || summary.Filters != 3 || summary.Permissions != 1 {
		t.Fatalf("summary = %+v, want package com.example.app components 2 filters 3 permissions 1", summary)
	}
}

func TestExplicitExportTrueCountsExposure(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Main", Kind: impl.KindActivity, Exported: boolPtr(true), Filters: []impl.IntentFilter{
				{Actions: []string{"android.intent.action.VIEW"}},
			}},
		},
	})
	state, err := a.ExportedState("app-1", "com.example.app.Main")
	if err != nil {
		t.Fatalf("ExportedState failed: %v", err)
	}
	if !state.Exported || state.Reason != impl.ReasonExplicit {
		t.Fatalf("state = %+v, want exported explicit", state)
	}
	verdict, err := a.ExposureVerdict("app-1")
	if err != nil {
		t.Fatalf("ExposureVerdict failed: %v", err)
	}
	if verdict.Total != 1 || len(verdict.Exposures) != 1 {
		t.Fatalf("verdict = %+v, want one exposure", verdict)
	}
	if verdict.Exposures[0].Component != "com.example.app.Main" || verdict.Exposures[0].Kind != impl.KindActivity {
		t.Fatalf("exposure = %+v", verdict.Exposures[0])
	}
}

func TestExplicitFalseWithFilterNotExposed(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Internal", Kind: impl.KindActivity, Exported: boolPtr(false), Filters: []impl.IntentFilter{
				{Actions: []string{"android.intent.action.VIEW"}},
			}},
		},
	})
	state, err := a.ExportedState("app-1", "com.example.app.Internal")
	if err != nil {
		t.Fatalf("ExportedState failed: %v", err)
	}
	if state.Exported || state.Reason != impl.ReasonNotExported {
		t.Fatalf("state = %+v, want not exported", state)
	}
	verdict, err := a.ExposureVerdict("app-1")
	if err != nil {
		t.Fatalf("ExposureVerdict failed: %v", err)
	}
	if verdict.Total != 0 {
		t.Fatalf("verdict total = %d, want 0", verdict.Total)
	}
}

func TestUndeclaredWithFilterImplicitExposure(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.DeepLink", Kind: impl.KindActivity, Filters: []impl.IntentFilter{
				{Actions: []string{"android.intent.action.VIEW"}, Categories: []string{"android.intent.category.BROWSABLE"}, Schemes: []string{"myapp"}},
			}},
		},
	})
	state, err := a.ExportedState("app-1", "com.example.app.DeepLink")
	if err != nil {
		t.Fatalf("ExportedState failed: %v", err)
	}
	if !state.Exported || state.Reason != impl.ReasonImplicitFilter {
		t.Fatalf("state = %+v, want implicit export", state)
	}
	verdict, err := a.ExposureVerdict("app-1")
	if err != nil {
		t.Fatalf("ExposureVerdict failed: %v", err)
	}
	if verdict.Total != 1 || verdict.Exposures[0].Entry != "android.intent.action.VIEW" {
		t.Fatalf("verdict = %+v, want one entry android.intent.action.VIEW", verdict)
	}
}

func TestUndeclaredWithoutFilterNotExported(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Plain", Kind: impl.KindService},
		},
	})
	state, err := a.ExportedState("app-1", "com.example.app.Plain")
	if err != nil {
		t.Fatalf("ExportedState failed: %v", err)
	}
	if state.Exported || state.Reason != impl.ReasonNotExported {
		t.Fatalf("state = %+v, want not exported", state)
	}
	if _, err := a.ExportedState("app-1", "com.example.app.Missing"); !errors.Is(err, impl.ErrUnknownComponent) {
		t.Fatalf("missing component error = %v, want ErrUnknownComponent", err)
	}
}

func TestNormalPermissionNotProtected(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Shared", Kind: impl.KindProvider, Exported: boolPtr(true), Permission: "com.example.permission.SHARED"},
		},
		Permissions: []impl.PermissionDecl{{Name: "com.example.permission.SHARED", Level: impl.LevelNormal}},
	})
	level, err := a.CheckPermissionLevel("app-1", "com.example.permission.SHARED")
	if err != nil {
		t.Fatalf("CheckPermissionLevel failed: %v", err)
	}
	if level != impl.LevelNormal {
		t.Fatalf("level = %q, want normal", level)
	}
	verdict, err := a.ExposureVerdict("app-1")
	if err != nil {
		t.Fatalf("ExposureVerdict failed: %v", err)
	}
	if verdict.Total != 1 {
		t.Fatalf("normal permission verdict total = %d, want 1 exposure", verdict.Total)
	}
}

func TestDangerousPermissionProtected(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Camera", Kind: impl.KindActivity, Exported: boolPtr(true), Permission: "android.permission.CAMERA"},
		},
		Permissions: []impl.PermissionDecl{{Name: "android.permission.CAMERA", Level: impl.LevelDangerous}},
	})
	verdict, err := a.ExposureVerdict("app-1")
	if err != nil {
		t.Fatalf("ExposureVerdict failed: %v", err)
	}
	if verdict.Total != 0 || len(verdict.Exposures) != 0 {
		t.Fatalf("dangerous permission verdict = %+v, want zero exposures", verdict)
	}
}

func TestUndeclaredPermissionIsUndefined(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Legacy", Kind: impl.KindActivity, Exported: boolPtr(true), Permission: "com.example.permission.UNDECLARED"},
		},
	})
	level, err := a.CheckPermissionLevel("app-1", "com.example.permission.UNDECLARED")
	if err != nil {
		t.Fatalf("CheckPermissionLevel failed: %v", err)
	}
	if level != impl.LevelUndefined {
		t.Fatalf("undeclared level = %q, want undefined", level)
	}
	verdict, err := a.ExposureVerdict("app-1")
	if err != nil {
		t.Fatalf("ExposureVerdict failed: %v", err)
	}
	if verdict.Total != 1 {
		t.Fatalf("undefined permission verdict total = %d, want exposure", verdict.Total)
	}
	if _, err := a.CheckPermissionLevel("app-1", "  "); !errors.Is(err, impl.ErrInvalidPermission) {
		t.Fatalf("blank permission error = %v, want ErrInvalidPermission", err)
	}
}

func TestMultipleFiltersCountOnceWithEntry(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Open", Kind: impl.KindActivity, Exported: boolPtr(true), Filters: []impl.IntentFilter{
				{Actions: []string{"android.intent.action.VIEW"}, Schemes: []string{"https"}},
				{Actions: []string{"android.intent.action.SEND"}, Categories: []string{"android.intent.category.DEFAULT"}},
				{Actions: []string{"android.intent.action.PICK"}},
			}},
		},
	})
	hits, err := a.AnalyzeIntentFilters("app-1", "com.example.app.Open")
	if err != nil {
		t.Fatalf("AnalyzeIntentFilters failed: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("filter hits = %d, want 3", len(hits))
	}
	if hits[1].Action != "android.intent.action.SEND" || hits[1].Category != "android.intent.category.DEFAULT" {
		t.Fatalf("second hit = %+v", hits[1])
	}
	verdict, err := a.ExposureVerdict("app-1")
	if err != nil {
		t.Fatalf("ExposureVerdict failed: %v", err)
	}
	if verdict.Total != 1 || len(verdict.Exposures) != 1 {
		t.Fatalf("verdict = %+v, want a single exposure", verdict)
	}
	if verdict.Exposures[0].Entry != "android.intent.action.VIEW" {
		t.Fatalf("entry = %q, want first declared action", verdict.Exposures[0].Entry)
	}
}

func TestComponentLimitRejectsWholeApp(t *testing.T) {
	a := impl.NewAndroidComponentAuditor(impl.AuditConfig{MaxComponents: 2, MaxFilters: 16, MaxPermissionRefs: 8, MaxSnapshotBytes: 1 << 12})
	manifest := impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.A", Kind: impl.KindActivity},
			{Name: "com.example.app.B", Kind: impl.KindService},
			{Name: "com.example.app.C", Kind: impl.KindReceiver},
		},
	}
	if err := a.RegisterApplication("app-1", manifest); !errors.Is(err, impl.ErrComponentLimit) {
		t.Fatalf("component limit error = %v, want ErrComponentLimit", err)
	}
	if _, err := a.ParseManifest("app-1"); !errors.Is(err, impl.ErrAppNotFound) {
		t.Fatalf("over limit app registered, error = %v", err)
	}
}

func TestFilterLimitEnforced(t *testing.T) {
	a := impl.NewAndroidComponentAuditor(impl.AuditConfig{MaxComponents: 4, MaxFilters: 1, MaxPermissionRefs: 8, MaxSnapshotBytes: 1 << 12})
	manifest := impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.A", Kind: impl.KindActivity, Filters: []impl.IntentFilter{
				{Actions: []string{"a"}},
				{Actions: []string{"b"}},
			}},
		},
	}
	if err := a.RegisterApplication("app-1", manifest); !errors.Is(err, impl.ErrFilterLimit) {
		t.Fatalf("filter limit error = %v, want ErrFilterLimit", err)
	}
}

func TestSplitPackagesMergeDedupes(t *testing.T) {
	a := newAndroidAuditor()
	parts := []impl.AppManifest{
		{
			Package: "com.example.app",
			Components: []impl.Component{
				{Name: "com.example.app.Main", Kind: impl.KindActivity, Exported: boolPtr(true), Filters: []impl.IntentFilter{
					{Actions: []string{"android.intent.action.MAIN"}},
				}},
			},
		},
		{
			Package: "com.example.app",
			Components: []impl.Component{
				{Name: "com.example.app.Main", Kind: impl.KindActivity, Exported: boolPtr(true), Filters: []impl.IntentFilter{
					{Actions: []string{"android.intent.action.MAIN"}},
					{Actions: []string{"android.intent.action.VIEW"}},
				}},
				{Name: "com.example.app.Sync", Kind: impl.KindService, Exported: boolPtr(true)},
			},
		},
	}
	if err := a.MergeSplitPackages("app-1", parts); err != nil {
		t.Fatalf("MergeSplitPackages failed: %v", err)
	}
	comps, err := a.EnumerateComponents("app-1")
	if err != nil {
		t.Fatalf("EnumerateComponents failed: %v", err)
	}
	if len(comps) != 2 {
		t.Fatalf("merged components = %d, want 2", len(comps))
	}
	summary, err := a.ParseManifest("app-1")
	if err != nil {
		t.Fatalf("ParseManifest failed: %v", err)
	}
	if summary.Components != 2 || summary.Filters != 2 {
		t.Fatalf("merged summary = %+v, want components 2 filters 2", summary)
	}
	hits, err := a.AnalyzeIntentFilters("app-1", "com.example.app.Main")
	if err != nil {
		t.Fatalf("AnalyzeIntentFilters failed: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("merged filter hits = %d, want 2", len(hits))
	}
	verdict, err := a.ExposureVerdict("app-1")
	if err != nil {
		t.Fatalf("ExposureVerdict failed: %v", err)
	}
	if verdict.Total != 2 {
		t.Fatalf("merged verdict total = %d, want 2", verdict.Total)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	a := newAndroidAuditor()
	mustRegisterApp(t, a, "app-1", impl.AppManifest{
		Package: "com.example.app",
		Components: []impl.Component{
			{Name: "com.example.app.Main", Kind: impl.KindActivity, Exported: boolPtr(true), Filters: []impl.IntentFilter{
				{Actions: []string{"android.intent.action.VIEW"}},
			}},
		},
		Permissions: []impl.PermissionDecl{{Name: "com.example.permission.X", Level: impl.LevelNormal}},
	})
	data, err := a.ExportSnapshot()
	if err != nil {
		t.Fatalf("ExportSnapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("empty snapshot payload")
	}
	restored := newAndroidAuditor()
	if err := restored.RestoreSnapshot(data); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	state, err := restored.ExportedState("app-1", "com.example.app.Main")
	if err != nil || !state.Exported {
		t.Fatalf("restored state = %+v err=%v", state, err)
	}
	level, err := restored.CheckPermissionLevel("app-1", "com.example.permission.X")
	if err != nil || level != impl.LevelNormal {
		t.Fatalf("restored permission = %q err=%v", level, err)
	}
	verdict, err := restored.ExposureVerdict("app-1")
	if err != nil || verdict.Total != 1 {
		t.Fatalf("restored verdict = %+v err=%v", verdict, err)
	}
}
