// WEB-590 LOWs: a dark-theme canvas repaints in print ink for paper, and canvas
// text follows the reader's root font size instead of a fixed px.

import test from "node:test";
import assert from "node:assert/strict";
import { readChartLite, loadDOMWithScript } from "./_helpers.mjs";

const CHART_LITE = readChartLite();
const GLYPH_WIDTH = 6;
const CANVAS_WIDTH = 320;
const PALE = "#e8e0d8";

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
  for (const op of ["scale", "clearRect", "beginPath", "closePath", "moveTo", "lineTo", "stroke", "fill", "arc", "fillRect", "strokeRect", "save", "restore", "setLineDash"]) {
    context[op] = (...args) => calls.push({ op, args });
  }
  context.fillText = (...args) => calls.push({ op: "fillText", args, textAlign: state.textAlign, fillStyle: state.fillStyle, font: state.font });
  context.measureText = (text) => ({ width: String(text).length * GLYPH_WIDTH });
  context.calls = calls;
  return context;
}

const PAYLOAD = {
  kind: "line",
  labels: ["1", "2", "3", "4", "5"],
  values: [36.4, 36.5, 36.45, 36.7, 36.9],
  markerIndex: 3,
  markerLabel: "Probable ovulation",
};

async function open({ rootFontSize = "", pale = false } = {}) {
  const html = `<!doctype html><html><head></head><body><div id="chart" class="chart-shell" data-value-suffix="°C" data-chart='${JSON.stringify(PAYLOAD)}'></div></body></html>`;
  const context = createRecordingContext();
  const dom = await loadDOMWithScript(CHART_LITE, {
    html,
    beforeRun(win) {
      win.HTMLCanvasElement.prototype.getContext = () => context;
      Object.defineProperty(win.HTMLElement.prototype, "clientWidth", { get: () => CANVAS_WIDTH });
      if (rootFontSize) {
        win.document.documentElement.style.fontSize = rootFontSize;
      }
      if (pale) {
        win.document.documentElement.style.setProperty("--text-muted", PALE);
      }
    },
  });
  return { dom, context };
}

function lastRender(calls) {
  return calls.slice(Math.max(0, calls.map((call) => call.op).lastIndexOf("clearRect")));
}

const isTick = (call) => call.op === "fillText" && /^3[67]/.test(String(call.args[0]));

function axisInk(calls) {
  return lastRender(calls).find(isTick).fillStyle;
}

test("a dark-theme canvas repaints in print ink and returns afterwards", async () => {
  const { dom, context } = await open({ pale: true });
  assert.equal(axisInk(context.calls), PALE, "the screen paint uses the theme ink");

  dom.window.dispatchEvent(new dom.window.Event("beforeprint"));
  const printInk = axisInk(context.calls);
  assert.notEqual(printInk, PALE, "the paper paint does not keep the pale ink");
  assert.match(printInk, /^#[0-4]/, `print ink is dark, got ${printInk}`);

  dom.window.dispatchEvent(new dom.window.Event("afterprint"));
  assert.equal(axisInk(context.calls), PALE, "the screen paint comes back after printing");
  dom.window.close();
});

test("canvas text grows with the root font size", async () => {
  const base = await open();
  const large = await open({ rootFontSize: "32px" });
  const fontOf = (calls) => lastRender(calls).find(isTick).font;
  assert.match(fontOf(base.context.calls), /^12px /);
  assert.match(fontOf(large.context.calls), /^24px /);
  base.dom.window.close();
  large.dom.window.close();
});

test("an enlarged marker label still fits the canvas", async () => {
  const { dom, context } = await open({ rootFontSize: "32px" });
  dom.window.close();
  const label = lastRender(context.calls).find((call) => call.op === "fillText" && call.args[0] === "Probable ovulation");
  const width = "Probable ovulation".length * GLYPH_WIDTH;
  const x = label.args[1];
  const left = label.textAlign === "right" ? x - width : x;
  assert.ok(left >= 0 && left + width <= CANVAS_WIDTH, `label spans ${left}..${left + width} of ${CANVAS_WIDTH}`);
});
