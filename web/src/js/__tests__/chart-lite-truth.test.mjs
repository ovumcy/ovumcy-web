// chart-lite draws the two stats charts. These tests pin the contract that
// makes them honest about the data behind them:
//
//   * a JSON `null` in the BBT series is an unlogged day — a gap, never a
//     reading. `Number(null)` is 0 and passes a finite check, which used to
//     draw unlogged days as real 0 °C points and floor the axis at zero.
//   * the BBT axis is scaled to the readings (the whole subject of the chart
//     is a ~0.3 °C biphasic shift, invisible on a 0–37 °C axis), with a floor
//     window so a flat cycle is not magnified into noise instead.
//   * the cycle-length series is a dot plot, not bars: bar length encodes
//     magnitude and therefore demands a zero-based axis, on which 28 d and
//     29 d are indistinguishable. Position encoding makes the non-zero
//     domain that separates them legitimate.
//
// jsdom has no canvas, so the tests install a recording 2D context and read
// the drawing calls back: grid lines give the plot box, filled arcs give the
// markers, stroked paths give the value line, and right-aligned text left of
// the plot gives the axis ticks.

import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { readChartLite, loadDOMWithScript } from "./_helpers.mjs";

const CHART_LITE = readChartLite();

// The recorder's measureText is deterministic: every glyph is this wide.
const GLYPH_WIDTH = 6;

function createRecordingContext() {
  const calls = [];
  const stack = [];
  const state = {
    strokeStyle: "",
    fillStyle: "",
    lineWidth: 1,
    lineCap: "butt",
    lineJoin: "miter",
    font: "",
    textAlign: "start",
    textBaseline: "alphabetic",
    dash: [],
  };

  const context = {};
  for (const property of Object.keys(state)) {
    if (property === "dash") {
      continue;
    }
    Object.defineProperty(context, property, {
      get: () => state[property],
      set: (value) => {
        state[property] = value;
      },
    });
  }

  function record(op, args) {
    calls.push({
      op,
      args,
      strokeStyle: state.strokeStyle,
      fillStyle: state.fillStyle,
      lineWidth: state.lineWidth,
      lineCap: state.lineCap,
      lineJoin: state.lineJoin,
      textAlign: state.textAlign,
      dash: state.dash.slice(),
    });
  }

  const plainOps = [
    "scale",
    "clearRect",
    "beginPath",
    "closePath",
    "moveTo",
    "lineTo",
    "stroke",
    "fill",
    "arc",
    "fillRect",
    "strokeRect",
    "fillText",
  ];
  for (const op of plainOps) {
    context[op] = (...args) => record(op, args);
  }

  context.setLineDash = (dash) => {
    // Array.from re-creates the pattern in this realm: an array built inside
    // the jsdom window is not deepEqual to a plain one here.
    state.dash = Array.isArray(dash) ? Array.from(dash) : [];
    record("setLineDash", [state.dash.slice()]);
  };
  context.save = () => {
    stack.push({ ...state, dash: state.dash.slice() });
    record("save", []);
  };
  context.restore = () => {
    const previous = stack.pop();
    if (previous) {
      Object.assign(state, previous);
    }
    record("restore", []);
  };
  context.measureText = (text) => ({ width: String(text).length * GLYPH_WIDTH });

  context.calls = calls;
  return context;
}

async function drawChart(payload, attributes = {}, lang = "") {
  const declared = Object.entries({ "data-chart": JSON.stringify(payload), ...attributes })
    .map(([name, value]) => `${name}='${value}'`)
    .join(" ");
  const html = `<!doctype html><html${lang ? ` lang="${lang}"` : ""}><head></head><body><div id="chart" class="chart-shell" ${declared}></div></body></html>`;

  let context = null;
  const dom = await loadDOMWithScript(CHART_LITE, {
    html,
    beforeRun(win) {
      context = createRecordingContext();
      win.HTMLCanvasElement.prototype.getContext = () => context;
    },
  });
  dom.window.close();

  assert.ok(context, "the recording context was installed");
  assert.ok(context.calls.length > 0, "the chart drew something onto the canvas");

  // jsdom fires its own DOMContentLoaded besides the one the helper dispatches,
  // so the chart may be drawn more than once into the same recorder. Every
  // render opens with clearRect: keep the calls of the last one.
  const start = context.calls.map((call) => call.op).lastIndexOf("clearRect");
  return context.calls.slice(Math.max(0, start));
}

// paths groups the recorded calls into beginPath..stroke/fill units.
function paths(calls) {
  const groups = [];
  let current = null;
  for (const call of calls) {
    if (call.op === "beginPath") {
      current = { ops: [], terminators: [] };
      groups.push(current);
      continue;
    }
    if (!current) {
      continue;
    }
    if (call.op === "stroke" || call.op === "fill") {
      current.terminators.push(call);
      continue;
    }
    if (call.op === "moveTo" || call.op === "lineTo" || call.op === "arc") {
      current.ops.push(call);
    }
  }
  return groups;
}

function gridBox(calls) {
  const grid = paths(calls)[0];
  assert.ok(grid, "the grid is the first path drawn");
  assert.ok(
    grid.ops.every((op) => op.op === "moveTo" || op.op === "lineTo"),
    "the grid is made of straight lines",
  );
  const stroke = grid.terminators.find((call) => call.op === "stroke");
  assert.ok(stroke, "the grid is stroked");
  assert.deepEqual(stroke.dash, [], "grid lines are solid, never dashed");
  assert.equal(stroke.lineWidth, 1, "grid lines are hairlines");

  const rows = [];
  for (let index = 0; index + 1 < grid.ops.length; index += 2) {
    const from = grid.ops[index];
    const to = grid.ops[index + 1];
    assert.equal(from.args[1], to.args[1], "every grid line is horizontal");
    rows.push({ y: from.args[1], left: from.args[0], right: to.args[0] });
  }
  assert.ok(rows.length >= 2, "the grid has at least two lines");

  return {
    left: rows[0].left,
    right: rows[0].right,
    top: Math.min(...rows.map((row) => row.y)),
    bottom: Math.max(...rows.map((row) => row.y)),
    rows,
  };
}

// markers are the filled discs drawn for each value.
function markers(calls) {
  return paths(calls)
    .filter(
      (group) =>
        group.ops.length === 1 &&
        group.ops[0].op === "arc" &&
        group.terminators.some((call) => call.op === "fill"),
    )
    .map((group) => ({
      x: group.ops[0].args[0],
      y: group.ops[0].args[1],
      radius: group.ops[0].args[2],
      fill: group.terminators[0].fillStyle,
    }));
}

// valueLine is the connected series path: a stroked, undashed polyline that is
// not the grid (the grid is the first path drawn).
function valueLine(calls) {
  const groups = paths(calls).slice(1);
  const line = groups.find(
    (group) =>
      group.ops.length > 0 &&
      group.ops.every((op) => op.op === "moveTo" || op.op === "lineTo") &&
      group.terminators.some((call) => call.op === "stroke" && call.dash.length === 0),
  );
  assert.ok(line, "the series is drawn as a connected path");
  return {
    ops: line.ops,
    stroke: line.terminators.find((call) => call.op === "stroke"),
    segments: line.ops.filter((op) => op.op === "moveTo").length,
    points: line.ops.map((op) => ({ x: op.args[0], y: op.args[1] })),
  };
}

// axisTicks are the value labels drawn to the left of the plot area.
function axisTicks(calls, box) {
  return calls
    .filter((call) => call.op === "fillText" && call.textAlign === "right" && call.args[1] < box.left)
    .map((call) => ({ text: call.args[0], value: Number.parseFloat(call.args[0]), y: call.args[2] }));
}

function labelInsidePlot(calls, box) {
  const label = calls.find(
    (call) => call.op === "fillText" && call.textAlign === "right" && call.args[1] > box.left,
  );
  assert.ok(label, "the reference line carries a label");
  const width = String(label.args[0]).length * GLYPH_WIDTH;
  return { text: label.args[0], right: label.args[1], left: label.args[1] - width, y: label.args[2] };
}

const BBT_ATTRIBUTES = {
  "data-value-suffix": "°C",
  "data-value-decimals": "1",
  "data-baseline-label": "Coverline",
};

test("an unlogged day is a gap: a null draws no marker and breaks the line", async () => {
  // Five unlogged days at the head of the cycle, then a gap in the middle:
  // exactly the shape buildCurrentCycleBBTSeries emits for a cycle whose
  // logging started on day 6.
  const values = [null, null, null, null, null, 36.5, 36.55, null, 36.8, 36.85];
  const calls = await drawChart(
    { kind: "line", labels: values.map((_, index) => String(index + 1)), values },
    BBT_ATTRIBUTES,
  );

  const drawn = markers(calls);
  assert.equal(drawn.length, 4, "only the four logged readings get a marker");

  const series = valueLine(calls);
  assert.equal(series.points.length, 4, "the path visits only the logged readings");
  assert.equal(series.segments, 2, "the null splits the path into two segments, not one line through a fabricated zero");

  const box = gridBox(calls);
  const ticks = axisTicks(calls, box);
  assert.ok(ticks.length > 0, "the axis is labelled");
  for (const tick of ticks) {
    assert.ok(tick.value > 30, `the axis is scaled to the readings, not to a fabricated zero (saw ${tick.text})`);
  }
});

test("a reading the shift check skipped is a hollow point between brackets, off the line", async () => {
  const values = [36.5, 36.55, 38.2, 36.6, 36.62];
  const excluded = ["", "", "outside the detection range", "", ""];
  const calls = await drawChart(
    { kind: "line", labels: values.map((_, index) => String(index + 1)), values, excluded },
    BBT_ATTRIBUTES,
  );

  const drawn = markers(calls);
  assert.equal(drawn.length, 5, "every reading keeps a point");
  const hollow = drawn.filter((marker) => marker.fill === "#ffffff");
  assert.equal(hollow.length, 1, "only the excluded reading is hollow");
  assert.equal(hollow[0].x, drawn[2].x);

  const brackets = paths(calls).filter(
    (group) =>
      group.ops.length === 8 &&
      group.ops.filter((op) => op.op === "moveTo").length === 2 &&
      group.ops.every((op) => op.op !== "arc"),
  );
  assert.equal(brackets.length, 1, "one pair of brackets is drawn");
  const xs = brackets[0].ops.map((op) => op.args[0]);
  assert.ok(Math.min(...xs) < hollow[0].x && Math.max(...xs) > hollow[0].x, "the brackets enclose the point");

  assert.equal(valueLine(calls).points.length, 4, "the excluded reading is left off the series line");
});

test("the BBT axis scales to the readings, with a tick every 0.2 °C", async () => {
  // Readings 36.4..36.9 -> domain [36.25, 37.05] (0.15 of padding on each
  // side, already wider than the 0.8 floor window) -> ticks at every multiple
  // of 0.2 inside it.
  const values = [36.4, 36.5, 36.45, 36.7, 36.9];
  const calls = await drawChart(
    { kind: "line", labels: values.map((_, index) => String(index + 1)), values },
    BBT_ATTRIBUTES,
  );

  const box = gridBox(calls);
  const ticks = axisTicks(calls, box);
  assert.deepEqual(
    ticks.map((tick) => tick.text),
    ["37.0°C", "36.8°C", "36.6°C", "36.4°C"],
    "the axis carries a tick every 0.2 °C across the padded data range",
  );

  // Every tick label sits on its own grid line, and a reading that equals a
  // tick is drawn at that tick's height: the value mapping and the axis
  // labels describe the same scale.
  const gridYs = box.rows.map((row) => row.y).sort((a, b) => a - b);
  const tickYs = ticks.map((tick) => tick.y).sort((a, b) => a - b);
  assert.equal(gridYs.length, tickYs.length, "one grid line per tick");
  for (let index = 0; index < gridYs.length; index += 1) {
    assert.ok(Math.abs(gridYs[index] - tickYs[index]) < 3, "tick labels sit on their grid lines");
  }

  const tick364 = ticks.find((tick) => tick.text === "36.4°C");
  const marker364 = markers(calls).find((marker) => Math.abs(marker.y - tick364.y) < 0.5);
  assert.ok(marker364, "the 36.4 °C reading is drawn at the 36.4 °C tick");
});

test("a Fahrenheit BBT dataset scales the axis floor and tick step, a Celsius one keeps 0.8/0.2", async () => {
  // Same shape of readings as the 0.2 °C tick test above, converted to °F
  // (×1.8 + 32): 97.52..98.42 (span 0.9), padded by 0.27 °F (0.15 * 1.8) on
  // each side lands exactly on the 1.44 °F floor window (0.8 °C * 1.8) ->
  // ticks every 0.4 °F, the readable step this order picks in place of the
  // unreadable 0.2 * 1.8 = 0.36. This dataset's padded span lands on the
  // floor whether the padding is scaled to 0.27 °F or left at an unscaled
  // 0.15 °F, so it does not by itself distinguish the two — see the
  // dedicated padding test below for that.
  const celsiusValues = [36.4, 36.5, 36.45, 36.7, 36.9];
  const fahrenheitValues = celsiusValues.map((value) => Math.round((value * 1.8 + 32) * 100) / 100);

  const fahrenheitCalls = await drawChart(
    { kind: "line", labels: fahrenheitValues.map((_, index) => String(index + 1)), values: fahrenheitValues },
    { "data-value-suffix": "°F", "data-value-decimals": "1", "data-baseline-label": "Coverline", "data-value-unit": "fahrenheit" },
  );
  const fahrenheitBox = gridBox(fahrenheitCalls);
  const fahrenheitTicks = axisTicks(fahrenheitCalls, fahrenheitBox);
  assert.deepEqual(
    fahrenheitTicks.map((tick) => tick.text),
    ["98.4°F", "98.0°F", "97.6°F"],
    "a °F dataset gets a °F-scaled floor span and a readable 0.4 °F tick step",
  );

  const celsiusCalls = await drawChart(
    { kind: "line", labels: celsiusValues.map((_, index) => String(index + 1)), values: celsiusValues },
    BBT_ATTRIBUTES,
  );
  const celsiusBox = gridBox(celsiusCalls);
  const celsiusTicks = axisTicks(celsiusCalls, celsiusBox);
  assert.deepEqual(
    celsiusTicks.map((tick) => tick.text),
    ["37.0°C", "36.8°C", "36.6°C", "36.4°C"],
    "a °C dataset (no data-value-unit='fahrenheit') keeps the 0.8/0.2 °C constants",
  );
});

test("a Fahrenheit BBT dataset with a spread past the floor gets 0.27 °F of padding, not 0.15 °F", async () => {
  // A 1.5 °F spread (97.0..98.5) pads, at the scaled 0.27 °F (0.15 * 1.8), to
  // a 2.04 °F domain -- clear of the 1.44 °F floor -- so the padding
  // constant itself sets the domain instead of being absorbed into the floor
  // widening the way the test above is. An unscaled 0.15 °F padding would
  // only reach 1.8 °F, also clear of the floor but landing on a different
  // domain and dropping the 96.8 °F tick.
  const values = [97.0, 97.3, 97.8, 98.5, 98.2];
  const calls = await drawChart(
    { kind: "line", labels: values.map((_, index) => String(index + 1)), values },
    { "data-value-suffix": "°F", "data-value-decimals": "1", "data-baseline-label": "Coverline", "data-value-unit": "fahrenheit" },
  );

  const box = gridBox(calls);
  const ticks = axisTicks(calls, box);
  assert.deepEqual(
    ticks.map((tick) => tick.text),
    ["98.4°F", "98.0°F", "97.6°F", "97.2°F", "96.8°F"],
    "the domain is padded by 0.27 °F (0.15 * 1.8), not the unscaled 0.15 °F that would drop the 96.8 °F tick",
  );
});

test("a flat BBT cycle keeps the 0.8 °C floor window instead of magnifying noise", async () => {
  // A 0.05 °C spread would pad to a 0.35 °C domain; the floor window widens
  // it around its centre (36.525) to [36.125, 36.925].
  const values = [36.5, 36.55, 36.5, 36.55];
  const calls = await drawChart(
    { kind: "line", labels: values.map((_, index) => String(index + 1)), values },
    BBT_ATTRIBUTES,
  );

  const box = gridBox(calls);
  const ticks = axisTicks(calls, box);
  assert.deepEqual(
    ticks.map((tick) => tick.text),
    ["36.8°C", "36.6°C", "36.4°C", "36.2°C"],
    "the axis spans the 0.8 °C floor window, so a flat cycle stays flat",
  );
});

test("the cycle-length series is a dot plot whose axis separates 28 d from 29 d", async () => {
  // Cycle lengths 28..30 -> domain [27, 31] (a day of padding each side,
  // already at the 4-day floor window) with a tick per day.
  const calls = await drawChart(
    {
      kind: "bar",
      labels: ["Jan", "Feb", "Mar", "Apr"],
      values: [28, 29, 28, 30],
      baseline: 29,
    },
    { "data-days-suffix": "d", "data-baseline-label": "Average" },
  );

  assert.ok(
    !calls.some((call) => call.op === "fillRect" || call.op === "strokeRect"),
    "cycle lengths are not drawn as bars: bar length encodes magnitude and would demand a zero-based axis",
  );

  const box = gridBox(calls);
  const ticks = axisTicks(calls, box);
  assert.deepEqual(
    ticks.map((tick) => tick.text),
    ["31d", "30d", "29d", "28d", "27d"],
    "the axis is a non-zero day domain around the data",
  );

  const drawn = markers(calls);
  assert.equal(drawn.length, 4, "every cycle gets a marker");
  for (const marker of drawn) {
    assert.ok(marker.radius >= 4, "markers are at least 8 px across");
  }

  const series = valueLine(calls);
  assert.equal(series.points.length, 4, "a hairline connects the markers");

  const [first, second] = drawn;
  assert.ok(
    Math.abs(first.y - second.y) > 24,
    `28 d and 29 d are visibly apart (saw ${Math.abs(first.y - second.y)} px)`,
  );
});

test("an empty axis suffix draws bare axis numbers; the default keeps the unit", async () => {
  const calls = await drawChart(
    { kind: "bar", labels: ["Jan", "Feb", "Mar", "Apr"], values: [28, 29, 28, 30], baseline: 29 },
    { "data-days-suffix": "d", "data-axis-suffix": "", "data-baseline-label": "Average" },
  );

  const box = gridBox(calls);
  assert.deepEqual(
    axisTicks(calls, box).map((tick) => tick.text),
    ["31", "30", "29", "28", "27"],
  );

  const suffixed = await drawChart(
    { kind: "bar", labels: ["Jan", "Feb", "Mar", "Apr"], values: [28, 29, 28, 30], baseline: 29 },
    { "data-days-suffix": "d", "data-baseline-label": "Average" },
  );
  assert.equal(axisTicks(suffixed, gridBox(suffixed))[0].text, "31d");
});

test("the average reference label stays inside the plot area", async () => {
  const calls = await drawChart(
    {
      kind: "bar",
      labels: ["Jan", "Feb", "Mar", "Apr"],
      values: [28, 29, 28, 30],
      baseline: 29,
    },
    { "data-days-suffix": "d", "data-baseline-label": "Average" },
  );

  const box = gridBox(calls);
  const label = labelInsidePlot(calls, box);
  assert.ok(
    label.right <= box.right - 12,
    `the label keeps padding from the right edge of the plot (label right ${label.right}, plot right ${box.right})`,
  );
  assert.ok(label.left >= box.left, "the label does not spill past the left edge of the plot");
  assert.ok(label.y > box.top && label.y < box.bottom, "the label sits inside the plot area");
});

// The Go formatter (internal/services/number_format.go) owns the rule: the
// exact value, half away from zero to one decimal, trailing zeros
// dropped, and the decimal separator of the page language. The chart labels
// must read the same as the card and caption beside them.
const NBSP = " ";

test("the average label keeps the half day and the page language's decimal separator", async () => {
  const payload = { kind: "bar", labels: ["Jan", "Feb", "Mar", "Apr"], values: [26, 35, 28, 30], baseline: 30.5 };
  const cases = [
    ["en", "30.5"],
    ["de", "30,5"],
    ["ru", "30,5"],
    ["fr-FR", "30,5"],
  ];
  for (const [lang, expected] of cases) {
    const calls = await drawChart(payload, { "data-days-suffix": `${NBSP}d`, "data-baseline-label": "Average" }, lang);
    const label = labelInsidePlot(calls, gridBox(calls));
    assert.equal(label.text, `Average ${expected}${NBSP}d`, `lang ${lang}`);
  }
});

test("the decimal-comma languages match the Go formatter's list", async () => {
  const go = readFileSync(path.join(process.cwd(), "internal", "services", "number_format.go"), "utf8");
  const commaLanguages = /case ((?:"[a-z]{2}",?\s*)+):\s*\n\s*return ","/.exec(go);
  assert.ok(commaLanguages, "found the decimal-comma case in number_format.go");
  const languages = [...commaLanguages[1].matchAll(/"([a-z]{2})"/g)].map((match) => match[1]);
  assert.ok(languages.length > 0);

  const payload = { kind: "bar", labels: ["Jan", "Feb", "Mar", "Apr"], values: [26, 35, 28, 30], baseline: 30.5 };
  for (const lang of [...languages, "en"]) {
    const calls = await drawChart(payload, { "data-days-suffix": "d", "data-baseline-label": "Average" }, lang);
    const separator = languages.includes(lang) ? "," : ".";
    assert.equal(labelInsidePlot(calls, gridBox(calls)).text, `Average 30${separator}5d`, `lang ${lang}`);
  }
});

test("BBT labels use the page language's separator", async () => {
  const values = [36.4, 36.6, 36.8];
  const calls = await drawChart(
    { kind: "line", labels: ["1", "2", "3"], values, baseline: 36.25 },
    { ...BBT_ATTRIBUTES, "data-value-suffix": `${NBSP}°C` },
    "ru",
  );
  const box = gridBox(calls);
  for (const tick of axisTicks(calls, box)) {
    assert.ok(!tick.text.includes("."), `no dot decimal in "${tick.text}"`);
  }
  assert.equal(labelInsidePlot(calls, box).text, `Coverline 36,3${NBSP}°C`);
});

// The dashed coverline stroke (the overlay is dotted, the series solid).
function coverlinePath(calls) {
  return paths(calls).find((group) =>
    group.terminators.some((call) => call.op === "stroke" && call.dash.length === 2 && call.dash[0] === 6),
  );
}

function overlayPath(calls) {
  return paths(calls).find((group) =>
    group.terminators.some((call) => call.op === "stroke" && call.dash.length === 2 && call.dash[0] === 2),
  );
}

test("the coverline runs across the whole charted cycle, edge to edge of the plot", async () => {
  const values = [36.3, 36.35, 36.4, 36.3, 36.35, 36.4, 36.7, 36.75, 36.8];
  const calls = await drawChart(
    { kind: "line", labels: values.map((_, index) => String(index + 1)), values, baseline: 36.4 },
    BBT_ATTRIBUTES,
  );

  const box = gridBox(calls);
  const coverline = coverlinePath(calls);
  assert.ok(coverline, "the coverline is drawn");
  const xs = coverline.ops.map((op) => op.args[0]);
  assert.equal(Math.min(...xs), box.left, "it starts at cycle day 1's edge, not at the shift");
  assert.equal(Math.max(...xs), box.right, "it runs to the last charted day");
});

test("the previous-cycle overlay draws only when switched on, dotted and under the series", async () => {
  const values = [36.3, 36.35, 36.4, 36.3, 36.35, 36.4];
  const previous = [36.1, null, 36.2, 36.25, 35.9, 36.3];
  const payload = { kind: "line", labels: values.map((_, index) => String(index + 1)), values, previous };

  const off = await drawChart(payload, BBT_ATTRIBUTES);
  assert.equal(overlayPath(off), undefined, "no overlay until the owner turns it on");
  assert.equal(markers(off).length, values.length, "only the current readings get points");

  const on = await drawChart(payload, { ...BBT_ATTRIBUTES, "data-chart-overlay-visible": "" });
  const overlay = overlayPath(on);
  assert.ok(overlay, "the overlay is drawn when switched on");
  assert.equal(overlay.ops.filter((op) => op.op === "moveTo").length, 2, "a missing previous reading is a gap");
  const groups = paths(on);
  const overlayIndex = groups.findIndex((group) =>
    group.terminators.some((call) => call.op === "stroke" && call.dash.length === 2 && call.dash[0] === 2),
  );
  const seriesIndex = groups.findIndex(
    (group, index) =>
      index > 0 &&
      group.ops.length > 0 &&
      group.ops.every((op) => op.op === "moveTo" || op.op === "lineTo") &&
      group.terminators.some((call) => call.op === "stroke" && call.dash.length === 0),
  );
  assert.ok(overlayIndex > 0 && overlayIndex < seriesIndex, "the overlay is drawn beneath the current series");
  const overlayDots = markers(on).filter((marker) => marker.radius === 2);
  assert.equal(overlayDots.length, 5, "every previous reading gets a small plain dot");
  assert.equal(markers(on).length - overlayDots.length, values.length, "the current points are unchanged");

  const box = gridBox(on);
  const lowest = Math.min(...axisTicks(on, box).map((tick) => tick.value));
  assert.ok(lowest <= 35.9, `the axis widens to the overlay's lowest reading (lowest tick ${lowest})`);
});

test("an excluded reading of the previous cycle is bracketed, off the dotted line and off the axis", async () => {
  const values = [36.3, 36.35, 36.4, 36.3, 36.35, 36.4];
  const previous = [36.2, 36.25, 39.4, 36.25, 36.3, 36.3];
  const payload = { kind: "line", labels: values.map((_, index) => String(index + 1)), values };
  const attributes = { ...BBT_ATTRIBUTES, "data-chart-overlay-visible": "" };

  const clean = previous.map((value, index) => (index === 2 ? null : value));
  const withoutFever = await drawChart({ ...payload, previous: clean }, attributes);
  const calls = await drawChart(
    { ...payload, previous, previousExcluded: ["", "", "outside the detection range", "", "", ""] },
    attributes,
  );

  const box = gridBox(calls);
  assert.deepEqual(
    axisTicks(calls, box).map((tick) => tick.value),
    axisTicks(withoutFever, gridBox(withoutFever)).map((tick) => tick.value),
    "the fever does not stretch the axis",
  );
  const overlay = overlayPath(calls);
  assert.equal(overlay.ops.filter((op) => op.op === "moveTo").length, 2, "the dotted line breaks at the excluded day");
  assert.equal(overlay.ops.length, 5, "and runs through the five readings that count");

  const points = markers(calls);
  assert.equal(points.filter((marker) => marker.radius === 2).length, 5, "only counted readings get the plain dot");
  // The current cycle has no excluded reading here, so the one bracketed
  // shape belongs to the previous cycle and stands on its third day.
  const brackets = paths(calls).filter(
    (group) => group.ops.length === 8 && group.ops.filter((op) => op.op === "moveTo").length === 2,
  );
  assert.equal(brackets.length, 1, "the excluded reading is set between brackets");
  const ys = brackets[0].ops.map((op) => op.args[1]);
  const middle = (Math.min(...ys) + Math.max(...ys)) / 2;
  assert.ok(middle >= 26 && middle <= box.top, `and is held at the top edge of the plot (drawn at ${middle})`);
});

test("a chart may fix its tick precision apart from its value precision", async () => {
  const values = [97.34, 97.43, 97.61, 97.52, 98.06, 98.24, 98.33];
  const calls = await drawChart(
    { kind: "line", labels: values.map((_, index) => String(index + 1)), values, baseline: 97.61 },
    {
      "data-value-suffix": "°F",
      "data-value-decimals": "2",
      "data-tick-decimals": "1",
      "data-baseline-label": "Coverline",
      "data-value-unit": "fahrenheit",
    },
  );

  const box = gridBox(calls);
  for (const tick of axisTicks(calls, box)) {
    assert.match(tick.text, /^\d+\.\d°F$/, `ticks keep one decimal (saw "${tick.text}")`);
  }
  assert.equal(labelInsidePlot(calls, box).text, "Coverline 97.61°F", "the coverline keeps the hundredth");
});

test("the overlay toggle is revealed, restores the remembered choice and repaints on change", async () => {
  const payload = { kind: "line", labels: ["1", "2", "3", "4", "5"], values: [36.3, 36.4, 36.35, 36.4, 36.3], previous: [36.1, 36.2, 36.2, 36.3, 36.2] };
  const html = `<!doctype html><html><head></head><body>
    <div id="bbt-chart" class="chart-shell" data-chart='${JSON.stringify(payload)}' data-value-suffix="°C" data-value-decimals="1"></div>
    <div data-chart-overlay-control hidden><label><input type="checkbox" data-chart-overlay-toggle="bbt-chart"> Show</label></div>
  </body></html>`;

  let context = null;
  const dom = await loadDOMWithScript(CHART_LITE, {
    html,
    beforeRun(win) {
      win.localStorage.setItem("ovumcy_bbt_previous_cycle", "on");
      context = createRecordingContext();
      win.HTMLCanvasElement.prototype.getContext = () => context;
    },
  });
  const { document } = dom.window;
  const chart = document.getElementById("bbt-chart");
  const toggle = document.querySelector("[data-chart-overlay-toggle]");

  assert.equal(document.querySelector("[data-chart-overlay-control]").hidden, false, "the script reveals the toggle");
  assert.equal(toggle.checked, true, "the remembered choice is restored");
  assert.ok(chart.hasAttribute("data-chart-overlay-visible"), "and applied before the paint");
  assert.ok(overlayPath(context.calls), "the overlay is painted");

  toggle.checked = false;
  toggle.dispatchEvent(new dom.window.Event("change", { bubbles: true }));
  assert.equal(chart.hasAttribute("data-chart-overlay-visible"), false);
  assert.equal(dom.window.localStorage.getItem("ovumcy_bbt_previous_cycle"), "off", "the choice is remembered");
  const start = context.calls.map((call) => call.op).lastIndexOf("clearRect");
  assert.equal(overlayPath(context.calls.slice(start)), undefined, "the repaint drops the overlay");
  dom.window.close();
});

// Point values are the centred numbers drawn inside the plot; the centred
// category labels under the x axis sit below the grid's bottom line.
function valueLabels(calls) {
  const box = gridBox(calls);
  return calls
    .filter((call) => call.op === "fillText" && call.textAlign === "center" && call.args[2] <= box.bottom)
    .map((call) => ({ text: String(call.args[0]), x: call.args[1], y: call.args[2] }));
}

test("each cycle-length point carries its value above the marker", async () => {
  const calls = await drawChart(
    { kind: "bar", labels: ["Jan", "Feb", "Mar", "Apr"], values: [28, 29, 28, 30], baseline: 29 },
    { "data-days-suffix": "d" },
  );

  const drawn = markers(calls);
  const labels = valueLabels(calls);
  assert.deepEqual(labels.map((label) => label.text), ["28", "29", "28", "30"]);
  labels.forEach((label, index) => {
    assert.ok(Math.abs(label.x - drawn[index].x) < 1, "the value is centred on its marker");
    assert.ok(label.y < drawn[index].y, "the value sits above its marker");
  });
});

test("dense cycle-length values thin out without overlapping and keep the newest", async () => {
  const values = Array.from({ length: 80 }, (_, index) => 26 + (index % 7));
  const calls = await drawChart(
    { kind: "bar", labels: values.map((_, index) => String(index)), values, baseline: 29 },
    { "data-days-suffix": "d" },
  );

  const labels = valueLabels(calls);
  assert.ok(labels.length > 1 && labels.length < values.length, `labels are thinned (drew ${labels.length})`);
  const drawn = markers(calls);
  assert.ok(Math.abs(labels[labels.length - 1].x - drawn[drawn.length - 1].x) < 1, "the newest cycle keeps its value");
  for (let index = 1; index < labels.length; index++) {
    const room = labels[index].x - labels[index - 1].x;
    const need = ((labels[index].text.length + labels[index - 1].text.length) * GLYPH_WIDTH) / 2;
    assert.ok(room >= need, `labels ${index - 1} and ${index} do not overlap`);
  }
});

test("the BBT series prints no per-point values", async () => {
  const calls = await drawChart(
    { kind: "line", labels: ["1", "2", "3"], values: [36.5, 36.6, 36.9] },
    { "data-value-suffix": "°C", "data-value-decimals": "1" },
  );
  assert.equal(valueLabels(calls).length, 0);
});
