package meter

import (
	"maps"
	"testing"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/plugin"
	"github.com/evcc-io/evcc/plugin/javascript"
	"github.com/evcc-io/evcc/util/templates"
	"github.com/evcc-io/evcc/util/test"
	"github.com/spf13/cast"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

func renderKostalPlenticoreBattery(t *testing.T, extra map[string]any) map[string]any {
	t.Helper()

	tmpl, err := templates.ByName(templates.Meter, "kostal-plenticore-gen2")
	require.NoError(t, err)

	values := map[string]any{
		"usage":      "battery",
		"host":       "127.0.0.1",
		"modbus":     "tcpip",
		"id":         71,
		"port":       1502,
		"watchdog":   "60s",
		"endianness": "little",
	}
	maps.Copy(values, extra)

	b, _, err := tmpl.RenderResult(templates.Meter, templates.RenderModeInstance, values)
	require.NoError(t, err)

	var res map[string]any
	require.NoError(t, yaml.Unmarshal(b, &res), string(b))
	return res
}

func kostalBatteryModeSteps(t *testing.T, res map[string]any) []any {
	t.Helper()

	mode := res["batterymode"].(map[string]any)
	require.Equal(t, "watchdog", mode["source"])
	seq := mode["set"].(map[string]any)
	require.Equal(t, "sequence", seq["source"])
	return seq["set"].([]any)
}

func TestKostalPlenticoreBatteryModes(t *testing.T) {
	res := renderKostalPlenticoreBattery(t, map[string]any{
		"maxchargepower":    8000,
		"maxdischargepower": 8000,
	})
	require.Equal(t, []any{"normal", "holddischarge", "charge", "holdcharge", "discharge"}, res["batterymodes"])

	res = renderKostalPlenticoreBattery(t, nil)
	require.Equal(t, []any{"normal", "holddischarge", "holdcharge"}, res["batterymodes"])
}

func TestKostalPlenticoreHoldDischargeWithoutMinSoc(t *testing.T) {
	for _, extra := range []map[string]any{nil, {"minsoc": 0}} {
		res := renderKostalPlenticoreBattery(t, extra)
		steps := kostalBatteryModeSteps(t, res)
		require.Len(t, steps, 1)

		sw := steps[0].(map[string]any)
		require.Equal(t, "switch", sw["source"])
		hold := sw["switch"].([]any)[1].(map[string]any)
		require.EqualValues(t, 2, hold["case"])
		require.EqualValues(t, 1040, hold["set"].(map[string]any)["set"].(map[string]any)["register"].(map[string]any)["address"])
		require.NotContains(t, string(mustYAML(t, res)), "address: 1042")
	}
}

func TestKostalPlenticoreHoldDischargeMinSoc(t *testing.T) {
	res := renderKostalPlenticoreBattery(t, map[string]any{
		"minsoc":            5,
		"maxchargepower":    8000,
		"maxdischargepower": 8000,
	})

	steps := kostalBatteryModeSteps(t, res)
	require.Len(t, steps, 2)

	js := steps[0].(map[string]any)
	require.Equal(t, "js", js["source"])
	require.Contains(t, js["script"], "configuredMinSoc = 5")
	require.NotContains(t, js["script"], "limitSoc")

	sw := steps[1].(map[string]any)
	require.Equal(t, "switch", sw["source"])
	hold := sw["switch"].([]any)[1].(map[string]any)
	require.EqualValues(t, 2, hold["case"])
	require.EqualValues(t, 1040, hold["set"].(map[string]any)["set"].(map[string]any)["register"].(map[string]any)["address"])

	writes := runKostalHoldScript(t, js["script"].(string), []kostalHoldStep{
		{mode: api.BatteryNormal, soc: 20},
		{mode: api.BatteryHoldDischarge, soc: 20.7},
		{mode: api.BatteryHoldDischarge, soc: 21.1},
		{mode: api.BatteryHoldDischarge, soc: 20.2},
		{mode: api.BatteryCharge, soc: 20.2},
		{mode: api.BatteryNormal, soc: 20.2},
		{mode: api.BatteryHoldCharge, soc: 20.2},
	})
	require.Equal(t, []int64{5, 21, 22, 22, 5, -1, -1}, writes)
}

func TestKostalPlenticoreHoldDischargeRestartRestoresConfiguredMinSoc(t *testing.T) {
	res := renderKostalPlenticoreBattery(t, map[string]any{"minsoc": 5})
	js := kostalBatteryModeSteps(t, res)[0].(map[string]any)

	writes := runKostalHoldScript(t, js["script"].(string), []kostalHoldStep{
		{mode: api.BatteryHoldDischarge, soc: 20.7},
	})
	require.Equal(t, []int64{21}, writes)

	writes = runKostalHoldScript(t, js["script"].(string), []kostalHoldStep{
		{mode: api.BatteryHoldDischarge, soc: 20.7},
		{mode: api.BatteryNormal, soc: 20.7},
	})
	require.Equal(t, []int64{21, 5}, writes)

	writes = runKostalHoldScript(t, js["script"].(string), []kostalHoldStep{
		{mode: api.BatteryNormal, soc: 20},
		{mode: api.BatteryNormal, soc: 20},
		{mode: api.BatteryCharge, soc: 20},
	})
	require.Equal(t, []int64{5, -1, -1}, writes)
}

func TestKostalPlenticoreHoldDischargeRejectsInvalidSoc(t *testing.T) {
	res := renderKostalPlenticoreBattery(t, map[string]any{"minsoc": 5})
	js := kostalBatteryModeSteps(t, res)[0].(map[string]any)

	p, err := plugin.NewJavascriptPluginFromConfig(t.Context(), map[string]any{
		"in": []map[string]any{
			{"name": "soc", "type": "float", "config": map[string]any{"source": "const", "value": 120}},
		},
		"script": js["script"],
		"out": []map[string]any{{
			"name": "minsoc",
			"type": "int",
			"config": map[string]any{
				"source":   "sleep",
				"duration": "0s",
			},
		}},
	})
	require.NoError(t, err)

	set, err := p.(plugin.IntSetter).IntSetter("batteryMode")
	require.NoError(t, err)
	require.Error(t, set(int64(api.BatteryHoldDischarge)))
}

func TestKostalPlenticoreTemplateConfig(t *testing.T) {
	_, err := NewFromConfig(t.Context(), "template", map[string]any{
		"template": "kostal-plenticore-gen2",
		"usage":    "battery",
		"host":     "127.0.0.1",
		"modbus":   "tcpip",
	})
	if err != nil && !test.Acceptable(err, acceptable) {
		t.Fatal(err)
	}
}

type kostalHoldStep struct {
	mode api.BatteryMode
	soc  float64
}

func runKostalHoldScript(t *testing.T, script string, steps []kostalHoldStep) []int64 {
	t.Helper()

	vmName := t.Name() + t.TempDir()
	vm, err := javascript.RegisteredVM(vmName, "var soc = 0; var writes = [];")
	require.NoError(t, err)

	p, err := plugin.NewJavascriptPluginFromConfig(t.Context(), map[string]any{
		"in": []map[string]any{{
			"name": "soc",
			"type": "float",
			"config": map[string]any{
				"source": "js",
				"vm":     vmName,
				"script": "soc",
			},
		}},
		"script": script,
		"out": []map[string]any{{
			"name": "minsoc",
			"type": "int",
			"config": map[string]any{
				"source": "js",
				"vm":     vmName,
				"script": "writes.push(minsoc); minsoc",
			},
		}},
	})
	require.NoError(t, err)

	set, err := p.(plugin.IntSetter).IntSetter("batteryMode")
	require.NoError(t, err)

	for _, step := range steps {
		javascript.Lock()
		require.NoError(t, vm.Set("soc", step.soc))
		javascript.Unlock()
		require.NoError(t, set(int64(step.mode)))
	}

	javascript.Lock()
	got, err := vm.Get("writes")
	javascript.Unlock()
	require.NoError(t, err)
	exported, err := got.Export()
	require.NoError(t, err)

	switch vals := exported.(type) {
	case []int64:
		return vals
	case []any:
		writes := make([]int64, 0, len(vals))
		for _, v := range vals {
			writes = append(writes, cast.ToInt64(v))
		}
		return writes
	default:
		t.Fatalf("unexpected writes type %T", exported)
		return nil
	}
}

func mustYAML(t *testing.T, v any) []byte {
	t.Helper()
	b, err := yaml.Marshal(v)
	require.NoError(t, err)
	return b
}
