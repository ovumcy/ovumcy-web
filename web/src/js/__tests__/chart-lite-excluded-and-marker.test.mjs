// WEB-592: a reading left out of the shift check stays on the chart as a
// bracketed point but does not join the line or set the y axis, and the
// ovulation marker's label stays inside the canvas near the right edge.

import test from "node:test";
import assert from "node:assert/strict";
import { readChartLite, loadDOMWithScript } from "./_helpers.mjs";

const CHART_LITE = readChartLite();
const GLYPH_WIDTH = 6;
const CANVAS_WIDTH = 320;
const SERIES_LINE_WIDTH = 2;

function createRecordingContext() {
  const calls = [];
  const state = { fillStyle: "", strokeStyle: "", lineWidth: 1, font: "", textAlign: "start", textBaseline: "alphabetic" };
  const context = {};
  for (const property of Object.keys(state)) {
    Object.defineProperty(context, property, {
      get: () => state[property],
      set: (value) => {
        state[property] = value;
      },
    });
  }
  for (const op of ["scale", "clearRect", "beginPath", "closePath", "moveTo", "lineTo", "fill", "arc", "fillRect", "strokeRect", "save", "restore", "setLineDash"]) {
    context[op] = (...args) => calls.push({ op, args });
  }
  context.stroke = () => calls.push({ op: "stroke", args: [], lineWidth: state.lineWidth });
  context.fillText = (...args) => calls.push({ op: "fillText", args, textAlign: state.textAlign });
  context.measureText = (text) => ({ width: String(text).length * GLYPH_WIDTH });
  context.calls = calls;
  return context;
}

async function render(payload, attributes = {}) {
  const declared = Object.entries({ "data-chart": JSON.stringify(payload), ...attributes })
    .map(([name, value]) => `${name}='${value}'`)
    .join(" ");
  const html = `<!doctype html><html><head></head><body><div id="chart" class="chart-shell" ${declared}></div></body></html>`;
  const context = createRecordingContext();
  const dom = await loadDOMWithScript(CHART_LITE, {
    html,
    beforeRun(win) {
      win.HTMLCanvasElement.prototype.getContext = () => context;
      Object.defineProperty(win.HTMLElement.prototype, "clientWidth", { get: () => CANVAS_WIDTH });
    },
  });
  dom.window.close();
  const start = context.calls.map((call) => call.op).lastIndexOf("clearRect");
  return context.calls.slice(Math.max(0, start));
}

// The series polyline: the path stroked at the series width.
function seriesPaths(calls) {
  const paths = [];
  let path = [];
  for (const call of calls) {
    if (call.op === "beginPath") {
      path = [];
    } else if (call.op === "moveTo" || call.op === "lineTo") {
      path.push(call);
    } else if (call.op === "stroke" && call.lineWidth === SERIES_LINE_WIDTH) {
      paths.push(path);
    }
  }
  return paths;
}

const READINGS = [36.3, 36.35, 36.3, 36.4, 37.2, 36.8, 36.85, 36.8];
const EXCLUDED = ["", "", "", "", "Alcohol", "", "", ""];
const BASE = { kind: "line", labels: READINGS.map((_, i) => String(i + 1)), values: READINGS, excluded: EXCLUDED };
const C = { "data-value-suffix": "°C" };

test("an excluded reading does not join the line", async () => {
  const [path] = seriesPaths(await render(BASE, C));
  const moves = path.filter((call) => call.op === "moveTo").length;
  const lines = path.filter((call) => call.op === "lineTo").length;
  assert.equal(moves, 2, "the line breaks at the excluded day");
  assert.equal(lines, 5, "the seven included readings form two runs");
});

test("an excluded reading does not set the y axis", async () => {
  const calls = await render(BASE, C);
  const ticks = calls
    .filter((call) => call.op === "fillText" && call.textAlign === "right")
    .map((call) => Number.parseFloat(String(call.args[0])));
  assert.ok(ticks.length > 0 && Math.max(...ticks) <= 37, `axis tops out at the included readings, not the 37.2 outlier, got ${ticks}`);
});

test("an excluded reading is still drawn, kept on the plot", async () => {
  const calls = await render(BASE, C);
  const excludedDiscs = calls.filter((call) => call.op === "arc" && call.args[2] === 4.5);
  assert.equal(excludedDiscs.length, READINGS.length, "every reading keeps its point, the excluded one bracketed");
  for (const call of excludedDiscs) {
    assert.ok(call.args[1] >= 0 && call.args[1] <= 280, `point y=${call.args[1]} stays inside the canvas`);
  }
});

test("a chart whose readings are all excluded still draws them", async () => {
  const calls = await render({ ...BASE, values: [37.1, 37.2], labels: ["1", "2"], excluded: ["Alcohol", "Alcohol"] }, C);
  assert.ok(calls.some((call) => call.op === "arc"), "points are drawn instead of the empty message");
});

test("the marker label near the right edge stays inside the canvas", async () => {
  const labels = READINGS.map((_, i) => String(i + 1));
  const calls = await render(
    { kind: "line", labels, values: READINGS, excluded: EXCLUDED.map(() => ""), markerIndex: 6, markerLabel: "Probable ovulation" },
    C,
  );
  const label = calls.find((call) => call.op === "fillText" && call.args[0] === "Probable ovulation");
  assert.ok(label, "the label is drawn");
  const width = "Probable ovulation".length * GLYPH_WIDTH;
  const x = label.args[1];
  const left = label.textAlign === "right" ? x - width : x;
  assert.ok(left >= 0 && left + width <= CANVAS_WIDTH, `label spans ${left}..${left + width} of ${CANVAS_WIDTH}`);
});

test("the marker label stays to the right of an early marker", async () => {
  const labels = READINGS.map((_, i) => String(i + 1));
  const calls = await render(
    { kind: "line", labels, values: READINGS, excluded: EXCLUDED.map(() => ""), markerIndex: 1, markerLabel: "Probable ovulation" },
    C,
  );
  const label = calls.find((call) => call.op === "fillText" && call.args[0] === "Probable ovulation");
  assert.equal(label.textAlign, "left");
});

test("the coverline label keeps clear of the plotted points and the marker", async () => {
  const count = 19;
  const values = Array.from({ length: count }, (_, i) => (i < 6 ? null : i < 14 ? 36.4 + (i % 3) * 0.03 : 36.8));
  const calls = await render(
    {
      kind: "line",
      labels: values.map((_, i) => String(i + 1)),
      values,
      baseline: 36.5,
      markerIndex: 14,
      markerLabel: "Probable ovulation",
    },
    { ...C, "data-baseline-label": "Coverline" },
  );
  const label = calls.find((call) => call.op === "fillText" && String(call.args[0]).startsWith("Coverline"));
  assert.ok(label, "the coverline label is drawn");
  const width = String(label.args[0]).length * GLYPH_WIDTH;
  const right = label.args[1];
  const y = label.args[2];
  for (const call of calls.filter((entry) => entry.op === "arc" && entry.args[2] === 4.5)) {
    const [px, py] = call.args;
    const inside = px >= right - width - 4.5 && px <= right + 4.5 && py >= y - 16.5 && py <= y + 4.5;
    assert.ok(!inside, `point (${px}, ${py}) sits under the coverline label`);
  }
});
