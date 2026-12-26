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

func TestKostalPlenticoreBatteryModes(t *testing.T) {
	res := renderKostalPlenticoreBattery(t, map[string]any{
		"maxchargepower":    8000,
		"maxdischargepower": 8000,
	})
	require.Equal(t, []any{"normal", "holddischarge", "charge", "holdcharge", "discharge"}, res["batterymodes"])

	res = renderKostalPlenticoreBattery(t, nil)
	require.Equal(t, []any{"normal", "holddischarge", "holdcharge"}, res["batterymodes"])
}

func TestKostalPlenticoreHoldDischargeMinSoc(t *testing.T) {
	res := renderKostalPlenticoreBattery(t, map[string]any{
		"maxchargepower":    8000,
		"maxdischargepower": 8000,
	})

	mode := res["batterymode"].(map[string]any)
	require.Equal(t, "watchdog", mode["source"])

	seq := mode["set"].(map[string]any)
	require.Equal(t, "sequence", seq["source"])
	steps := seq["set"].([]any)
	require.Len(t, steps, 2)

	js := steps[0].(map[string]any)
	require.Equal(t, "js", js["source"])

	sw := steps[1].(map[string]any)
	require.Equal(t, "switch", sw["source"])
	hold := sw["switch"].([]any)[1].(map[string]any)
	require.EqualValues(t, 2, hold["case"])
	require.EqualValues(t, 1040, hold["set"].(map[string]any)["set"].(map[string]any)["register"].(map[string]any)["address"])

	vmName := t.Name()
	vm, err := javascript.RegisteredVM(vmName, "var soc = 20; var minsoc = 5; var writes = [];")
	require.NoError(t, err)

	p, err := plugin.NewJavascriptPluginFromConfig(t.Context(), map[string]any{
		"in": []map[string]any{
			{
				"name": "soc",
				"type": "float",
				"config": map[string]any{
					"source": "js",
					"vm":     vmName,
					"script": "soc",
				},
			},
			{
				"name": "minsoc",
				"type": "float",
				"config": map[string]any{
					"source": "js",
					"vm":     vmName,
					"script": "minsoc",
				},
			},
		},
		"script": js["script"],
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

	setVM := func(soc, minSoc float64) {
		javascript.Lock()
		defer javascript.Unlock()
		require.NoError(t, vm.Set("soc", soc))
		require.NoError(t, vm.Set("minsoc", minSoc))
	}

	set, err := p.(plugin.IntSetter).IntSetter("batteryMode")
	require.NoError(t, err)

	setVM(20, 5)
	require.NoError(t, set(int64(api.BatteryNormal)))

	setVM(20, 5)
	require.NoError(t, set(int64(api.BatteryHoldDischarge)))

	setVM(21, 20)
	require.NoError(t, set(int64(api.BatteryHoldDischarge)))

	setVM(20, 21)
	require.NoError(t, set(int64(api.BatteryHoldDischarge)))

	setVM(20, 21)
	require.NoError(t, set(int64(api.BatteryCharge)))
	require.NoError(t, set(int64(api.BatteryNormal)))
	require.NoError(t, set(int64(api.BatteryHoldCharge)))

	javascript.Lock()
	got, err := vm.Get("writes")
	javascript.Unlock()
	require.NoError(t, err)
	exported, err := got.Export()
	require.NoError(t, err)

	var writes []int64
	switch vals := exported.(type) {
	case []int64:
		writes = vals
	case []any:
		writes = make([]int64, 0, len(vals))
		for _, v := range vals {
			writes = append(writes, cast.ToInt64(v))
		}
	default:
		t.Fatalf("unexpected writes type %T", exported)
	}

	require.Equal(t, []int64{-1, 20, 21, 21, 5, -1, -1}, writes)
}

func TestKostalPlenticoreHoldDischargeRejectsInvalidSoc(t *testing.T) {
	res := renderKostalPlenticoreBattery(t, nil)
	js := res["batterymode"].(map[string]any)["set"].(map[string]any)["set"].([]any)[0].(map[string]any)

	p, err := plugin.NewJavascriptPluginFromConfig(t.Context(), map[string]any{
		"in": []map[string]any{
			{"name": "soc", "type": "float", "config": map[string]any{"source": "const", "value": 120}},
			{"name": "minsoc", "type": "float", "config": map[string]any{"source": "const", "value": 5}},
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
