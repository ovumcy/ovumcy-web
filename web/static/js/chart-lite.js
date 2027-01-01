(function () {
  "use strict";

  var CHART_SELECTOR = "[data-chart]";
  var RESIZE_DEBOUNCE_MS = 140;
  var MAX_VISIBLE_LABELS = 10;

  // The "line" series is the current cycle's basal body temperature in °C,
  // whose whole subject is a ~0.3 °C biphasic shift: on a zero-based or
  // otherwise data-agnostic axis that shift is invisible. The domain is the
  // reading range plus a little air, widened to a floor window so that a flat
  // cycle is not magnified into noise instead.
  var BBT_DOMAIN_PADDING = 0.15;
  var BBT_DOMAIN_MIN_SPAN = 0.8;
  var BBT_TICK_STEP = 0.2;

  // A °F reading is its °C counterpart times 1.8, so a °F axis needs the same
  // multiple to keep the same physical density: the floor window scales
  // exactly (0.8 * 1.8 = 1.44), but the tick step does not carry over —
  // 0.2 * 1.8 = 0.36 is not a step an owner would read a thermometer in. 0.4
  // is the nearest step that stays legible while keeping the tick count in
  // the same range as the °C axis produces.
  var BBT_DOMAIN_MIN_SPAN_FAHRENHEIT = 1.44;
  var BBT_TICK_STEP_FAHRENHEIT = 0.4;
  // The padding around the reading range scales exactly like the floor
  // window: 0.15 * 1.8 = 0.27.
  var BBT_DOMAIN_PADDING_FAHRENHEIT = 0.27;

  // The "bar" series is one cycle length in whole days per completed cycle.
  var CYCLE_DOMAIN_PADDING = 1;
  var CYCLE_DOMAIN_MIN_SPAN = 4;

  var MAX_TICKS = 8;
  var SERIES_LINE_WIDTH = 2.6;
  var HAIRLINE_WIDTH = 1;
  var MARKER_RADIUS = 5;
  var Y_LABEL_FONT_SIZE = 13;
  var MARKER_RING_WIDTH = 2;
  var BASELINE_LABEL_INSET = 12;

  // The crosshair is opt-in: a chart declares data-chart-hover when it has a
  // text equivalent underneath it, so hovering can never be the only way to a
  // value.
  var HOVER_ATTRIBUTE = "data-chart-hover";

  // The previous-cycle overlay is opt-in, remembered like the dashboard's
  // cycle-view choices. The server clips it to the days the current cycle
  // already spans, so it never runs ahead of today.
  var OVERLAY_ATTRIBUTE = "data-chart-overlay-visible";
  var OVERLAY_TOGGLE_SELECTOR = "[data-chart-overlay-toggle]";
  var OVERLAY_STORAGE_KEY = "ovumcy_bbt_previous_cycle";
  var OVERLAY_DASH = [2, 4];
  var OVERLAY_POINT_RADIUS = 2;
  // One pixel more: at 2 px the hollow of an excluded reading closes up.
  var OVERLAY_EXCLUDED_RADIUS = 3;
  // Past these fractions of the plot width the tooltip would hang off the
  // shell, so it anchors by its near edge instead of by its centre.
  var TOOLTIP_START_FRACTION = 0.18;
  var TOOLTIP_END_FRACTION = 0.82;

  function isFiniteNumber(value) {
    return typeof value === "number" && isFinite(value);
  }

  // A non-value is a gap, never a reading: the server emits JSON null for a
  // day with no measurement, and Number(null) is 0 — a value that passes every
  // finite check, draws an unlogged day as a real 0 °C point and drags the
  // axis down to zero. Reject the non-values before Number() ever sees them.
  function toFiniteNumber(value) {
    if (value === null || value === undefined) {
      return null;
    }
    if (typeof value === "string" && value.trim() === "") {
      return null;
    }
    var numeric = Number(value);
    return isFiniteNumber(numeric) ? numeric : null;
  }

  function toText(value) {
    if (value === null || value === undefined) {
      return "";
    }
    return String(value);
  }

  function numericValues(values) {
    var result = [];
    for (var index = 0; index < values.length; index++) {
      if (isFiniteNumber(values[index])) {
        result.push(values[index]);
      }
    }
    return result;
  }

  function withoutExcluded(values, excluded) {
    return values.map(function (value, index) {
      return excluded[index] ? null : value;
    });
  }

  function cssVar(name, fallback) {
    var raw = getComputedStyle(document.documentElement).getPropertyValue(name);
    var value = raw ? raw.trim() : "";
    return value || fallback;
  }

  // Canvas text is sized in px, so it follows the reader's root font size only
  // by being scaled with it (never below the designed size).
  var textScale = 1;
  function readTextScale() {
    var size = parseFloat(getComputedStyle(document.documentElement).fontSize);
    return isFiniteNumber(size) && size > 0 ? Math.min(2.5, Math.max(1, size / 16)) : 1;
  }
  function chartFont(px) {
    return Math.round(px * textScale * 10) / 10 + "px Quicksand, Nunito, sans-serif";
  }

  // While printing, the ink is fixed: the page's print styles flip the colour
  // tokens to black on white, but a canvas keeps whatever it was painted with,
  // and the tokens are not yet in print mode when beforeprint fires.
  var printing = false;
  var PRINT_COLORS = {
    grid: "rgba(0, 0, 0, 0.18)",
    line: "#8a4a1f",
    dot: "#8a4a1f",
    baseline: "#555555",
    label: "#333333",
    value: "#111111",
    overlay: "#555555",
    surface: "#ffffff"
  };

  function parseChartData(container) {
    var raw = container.getAttribute("data-chart");
    if (!raw) {
      return null;
    }

    try {
      var parsed = JSON.parse(raw);
      if (!parsed || typeof parsed !== "object") {
        return null;
      }

      var labelsSource = Array.isArray(parsed.labels) ? parsed.labels : [];
      var valuesSource = Array.isArray(parsed.values) ? parsed.values : [];
      var values = [];
      var labels = [];
      var kind = parsed.kind === "bar" ? "bar" : "line";
      var valueCount = kind === "line"
        ? Math.max(labelsSource.length, valuesSource.length)
        : valuesSource.length;

      for (var index = 0; index < valueCount; index++) {
        var numeric = toFiniteNumber(valuesSource[index]);
        var label = index < labelsSource.length ? toText(labelsSource[index]).trim() : "";

        if (kind === "line") {
          values.push(isFiniteNumber(numeric) ? numeric : null);
          labels.push(label || String(index + 1));
          continue;
        }

        if (!isFiniteNumber(numeric)) {
          continue;
        }
        values.push(numeric);
        labels.push(label || String(index + 1));
      }

      // Per-point text for the hover readout, aligned to the labels: the
      // calendar date the x axis has no room for, and the reading already
      // rendered by the server — the same string the table twin prints, so a
      // rounding rule cannot differ between the two halves of one card.
      var datesSource = Array.isArray(parsed.dates) ? parsed.dates : [];
      var valueTextsSource = Array.isArray(parsed.valueTexts) ? parsed.valueTexts : [];
      // The reason a reading was left out of the shift check, empty for one
      // that was read: a non-empty entry is drawn bracketed.
      var excludedSource = Array.isArray(parsed.excluded) ? parsed.excluded : [];
      var dates = [];
      var valueTexts = [];
      var excluded = [];
      for (var textIndex = 0; textIndex < labels.length; textIndex++) {
        dates.push(textIndex < datesSource.length ? toText(datesSource[textIndex]).trim() : "");
        valueTexts.push(textIndex < valueTextsSource.length ? toText(valueTextsSource[textIndex]).trim() : "");
        excluded.push(textIndex < excludedSource.length ? toText(excludedSource[textIndex]).trim() : "");
      }

      var baseline = toFiniteNumber(parsed.baseline);
      if (!isFiniteNumber(baseline) || baseline <= 0) {
        baseline = null;
      }

      // The previous cycle's readings by cycle day, aligned to the labels; a
      // gap is null exactly as in the main series.
      var previousSource = kind === "line" && Array.isArray(parsed.previous) ? parsed.previous : [];
      var previousExcludedSource = Array.isArray(parsed.previousExcluded) ? parsed.previousExcluded : [];
      var previous = [];
      var previousExcluded = [];
      var hasPrevious = false;
      for (var previousIndex = 0; previousIndex < labels.length; previousIndex++) {
        var previousValue = toFiniteNumber(previousSource[previousIndex]);
        previous.push(previousValue);
        previousExcluded.push(toText(previousExcludedSource[previousIndex]).trim());
        hasPrevious = hasPrevious || isFiniteNumber(previousValue);
      }

      var markerIndex = toFiniteNumber(parsed.markerIndex);
      if (!isFiniteNumber(markerIndex) || markerIndex < 0 || markerIndex >= labels.length) {
        markerIndex = null;
      } else {
        markerIndex = Math.round(markerIndex);
      }

      return {
        labels: labels,
        values: values,
        dates: dates,
        valueTexts: valueTexts,
        excluded: excluded,
        baseline: baseline,
        previous: hasPrevious ? previous : null,
        previousExcluded: previousExcluded,
        kind: kind,
        markerIndex: markerIndex,
        markerLabel: toText(parsed.markerLabel).trim()
      };
    } catch {
      return null;
    }
  }

  function renderMessage(container, text) {
    container.textContent = "";
    var content = document.createElement("div");
    content.className = "flex h-full items-center justify-center text-sm journal-muted";
    content.textContent = text;
    container.appendChild(content);
  }

  function getContainerSize(container) {
    var width = Math.max(240, Math.floor(container.clientWidth || 640));
    var height = Math.max(190, Math.floor(container.clientHeight || 280));
    return { width: width, height: height };
  }

  function createCanvas(container, size) {
    var canvas = document.createElement("canvas");
    var context = canvas.getContext("2d");
    if (!context) {
      return null;
    }
    var dpr = Math.max(1, window.devicePixelRatio || 1);

    canvas.width = Math.floor(size.width * dpr);
    canvas.height = Math.floor(size.height * dpr);
    canvas.className = "chart-canvas";
    canvas.setAttribute("aria-hidden", "true");
    canvas.style.display = "block";
    canvas.style.width = size.width + "px";
    canvas.style.height = size.height + "px";
    canvas.style.maxWidth = "100%";
    container.appendChild(canvas);

    context.scale(dpr, dpr);

    return {
      canvas: canvas,
      context: context
    };
  }

  function roundValue(value) {
    return Math.round(value * 1e6) / 1e6;
  }

  // widenToSpan grows a range around its centre until it is at least minSpan
  // wide, so a cycle whose readings barely move is not blown up to full height.
  function widenToSpan(min, max, minSpan) {
    var span = max - min;
    if (span >= minSpan) {
      return { min: min, max: max };
    }
    var grow = (minSpan - span) / 2;
    return { min: min - grow, max: max + grow };
  }

  function fitTickStep(span, step) {
    var fitted = step > 0 ? step : 1;
    while (span / fitted > MAX_TICKS) {
      fitted *= 2;
    }
    return fitted;
  }

  function createDomain(values, baseline, kind, isFahrenheitUnit) {
    var rangeValues = numericValues(values);
    if (isFiniteNumber(baseline)) {
      rangeValues.push(baseline);
    }

    if (!rangeValues.length) {
      return null;
    }

    var minValue = Math.min.apply(null, rangeValues);
    var maxValue = Math.max.apply(null, rangeValues);

    if (kind === "bar") {
      var days = widenToSpan(
        Math.floor(minValue) - CYCLE_DOMAIN_PADDING,
        Math.ceil(maxValue) + CYCLE_DOMAIN_PADDING,
        CYCLE_DOMAIN_MIN_SPAN
      );
      var dayMin = Math.floor(days.min);
      var dayMax = Math.ceil(days.max);
      return {
        min: dayMin,
        max: dayMax,
        step: fitTickStep(dayMax - dayMin, Math.max(1, Math.ceil((dayMax - dayMin) / 4)))
      };
    }

    var domainMinSpan = isFahrenheitUnit ? BBT_DOMAIN_MIN_SPAN_FAHRENHEIT : BBT_DOMAIN_MIN_SPAN;
    var tickStep = isFahrenheitUnit ? BBT_TICK_STEP_FAHRENHEIT : BBT_TICK_STEP;
    var domainPadding = isFahrenheitUnit ? BBT_DOMAIN_PADDING_FAHRENHEIT : BBT_DOMAIN_PADDING;
    var reading = widenToSpan(
      minValue - domainPadding,
      maxValue + domainPadding,
      domainMinSpan
    );
    return {
      min: roundValue(reading.min),
      max: roundValue(reading.max),
      step: fitTickStep(reading.max - reading.min, tickStep)
    };
  }

  // domainTicks are the multiples of the domain's step that fall inside it —
  // the values that get a grid hairline and an axis label.
  function domainTicks(domain) {
    var step = isFiniteNumber(domain.step) && domain.step > 0 ? domain.step : 0;
    if (!step) {
      return [domain.min, domain.max];
    }

    var ticks = [];
    var value = Math.ceil(roundValue(domain.min / step)) * step;
    for (var guard = 0; guard <= MAX_TICKS + 1; guard++) {
      var tick = roundValue(value);
      if (tick > domain.max + step / 1000) {
        break;
      }
      ticks.push(tick);
      value += step;
    }

    return ticks.length ? ticks : [domain.min, domain.max];
  }

  // Languages that print a decimal comma; mirrors decimalSeparatorFor in
  // internal/services/number_format.go.
  var DECIMAL_COMMA_LANGUAGES = { da: true, de: true, es: true, fr: true, it: true, ru: true };

  function decimalSeparator() {
    var lang = String(document.documentElement.getAttribute("lang") || "").toLowerCase();
    return DECIMAL_COMMA_LANGUAGES[lang.split(/[-_]/)[0]] ? "," : ".";
  }

  // Same rule as the Go formatter: the exact value, half away from zero
  // (toFixed does this on the binary value), trailing zeros dropped, the page
  // language's decimal separator. An axis column passes fixed so its labels
  // keep one precision (37,0 / 36,8) instead of mixing 37 with 36,8.
  function formatChartValue(value, suffix, decimals, fixed) {
    var precision = Math.max(0, Math.min(2, Math.round(Number(decimals) || 0)));
    var numeric = Number(value);
    if (!isFiniteNumber(numeric)) {
      return "";
    }

    var rendered = numeric.toFixed(precision);
    if (!fixed && rendered.indexOf(".") >= 0) {
      rendered = rendered.replace(/0+$/, "").replace(/\.$/, "");
    }
    if (rendered === "-0") {
      rendered = "0";
    }
    return rendered.replace(".", decimalSeparator()) + String(suffix || "");
  }

  // The grid is a set of solid hairlines, one per axis tick: a dashed grid
  // competes with the dashed reference line for meaning.
  function drawGrid(context, padding, width, ticks, yForValue, color) {
    context.save();
    context.setLineDash([]);
    context.strokeStyle = color;
    context.lineWidth = HAIRLINE_WIDTH;
    context.beginPath();

    for (var index = 0; index < ticks.length; index++) {
      var y = yForValue(ticks[index]);
      context.moveTo(padding.left, y);
      context.lineTo(padding.left + width, y);
    }

    context.stroke();
    context.restore();
  }

  // Whether a straight stretch of the data line passes through a box, the
  // line's own width counted in.
  function segmentCrossesBox(segment, left, top, right, bottom) {
    var pad = SERIES_LINE_WIDTH / 2;
    var x1 = segment.x1;
    var y1 = segment.y1;
    var x2 = segment.x2;
    var y2 = segment.y2;
    var spanLeft = Math.max(Math.min(x1, x2), left - pad);
    var spanRight = Math.min(Math.max(x1, x2), right + pad);
    if (spanLeft > spanRight) {
      return false;
    }
    var yAt = function (x) {
      return x2 === x1 ? y1 : y1 + ((y2 - y1) * (x - x1)) / (x2 - x1);
    };
    var yLeft = yAt(spanLeft);
    var yRight = yAt(spanRight);
    if (x2 === x1) {
      yLeft = Math.min(y1, y2);
      yRight = Math.max(y1, y2);
    }
    return Math.max(yLeft, yRight) >= top - pad && Math.min(yLeft, yRight) <= bottom + pad;
  }

  function drawBaseline(context, padding, width, height, yForValue, baseline, baselineLabel, valueSuffix, valueDecimals, color, obstacles, markerX, segments) {
    var baselineY = yForValue(baseline);

    context.save();
    context.setLineDash([6, 4]);
    context.strokeStyle = color;
    context.lineWidth = SERIES_LINE_WIDTH;
    context.beginPath();
    context.moveTo(padding.left, baselineY);
    context.lineTo(padding.left + width, baselineY);
    context.stroke();
    context.restore();

    if (baselineLabel && baselineLabel.trim()) {
      context.fillStyle = color;
      context.font = chartFont(10);
      context.textAlign = "right";
      context.textBaseline = "bottom";
      // The label belongs to the plot area, so it is inset from every edge of
      // it rather than pinned against the right-hand one.
      var text = baselineLabel + " " + formatChartValue(baseline, valueSuffix, valueDecimals);
      var textWidth = context.measureText ? context.measureText(text).width : 0;
      var rightEdge = padding.left + width - BASELINE_LABEL_INSET;
      var leftEdge = padding.left + BASELINE_LABEL_INSET + textWidth;
      var clampY = function (y) {
        return Math.min(padding.top + height - BASELINE_LABEL_INSET / 2, Math.max(padding.top + BASELINE_LABEL_INSET, y));
      };
      // Above or below the line, at either end: the first place no plotted
      // point or the marker line runs through wins; right-above is the default.
      var candidates = [
        { right: rightEdge, y: clampY(baselineY - 6) },
        { right: leftEdge, y: clampY(baselineY - 6) },
        { right: rightEdge, y: clampY(baselineY + 14) },
        { right: leftEdge, y: clampY(baselineY + 14) }
      ];
      // On a narrow plot the two ends can both sit on the data line, so the
      // label also slides along the reference line, above then below it, in
      // steps until a spot clear of the line shows up.
      var slideStep = 8;
      for (var slideRight = rightEdge - slideStep; slideRight - textWidth >= padding.left; slideRight -= slideStep) {
        candidates.push({ right: slideRight, y: clampY(baselineY - 6) });
        candidates.push({ right: slideRight, y: clampY(baselineY + 14) });
      }
      var best = null;
      var bestScore = Infinity;
      for (var candidateIndex = 0; candidateIndex < candidates.length; candidateIndex++) {
        var candidate = candidates[candidateIndex];
        if (candidate.right - textWidth < padding.left) {
          candidate.right = padding.left + textWidth;
        }
        var score = 0;
        var segmentList = segments || [];
        for (var segmentIndex = 0; segmentIndex < segmentList.length; segmentIndex++) {
          if (segmentCrossesBox(segmentList[segmentIndex], candidate.right - textWidth, candidate.y - 12, candidate.right, candidate.y)) {
            score++;
          }
        }
        var obstacleList = obstacles || [];
        for (var obstacleIndex = 0; obstacleIndex < obstacleList.length; obstacleIndex++) {
          var obstacle = obstacleList[obstacleIndex];
          if (
            obstacle.x >= candidate.right - textWidth - MARKER_RADIUS &&
            obstacle.x <= candidate.right + MARKER_RADIUS &&
            obstacle.y >= candidate.y - 12 - MARKER_RADIUS &&
            obstacle.y <= candidate.y + MARKER_RADIUS
          ) {
            score++;
          }
        }
        if (
          isFiniteNumber(markerX) &&
          markerX >= candidate.right - textWidth - 2 &&
          markerX <= candidate.right + 2
        ) {
          score++;
        }
        if (score < bestScore) {
          best = candidate;
          bestScore = score;
        }
      }
      context.fillText(text, best.right, best.y);
    }
  }

  function drawValueLine(context, values, xForIndex, yForValue, color, lineWidth) {
    var hasSegment = false;
    if (!values.length) {
      return;
    }

    context.save();
    context.setLineDash([]);
    context.strokeStyle = color;
    context.lineWidth = lineWidth;
    context.lineCap = "round";
    context.lineJoin = "round";
    context.beginPath();

    for (var index = 0; index < values.length; index++) {
      if (!isFiniteNumber(values[index])) {
        hasSegment = false;
        continue;
      }
      var x = xForIndex(index);
      var y = yForValue(values[index]);
      if (!hasSegment) {
        context.moveTo(x, y);
        hasSegment = true;
      } else {
        context.lineTo(x, y);
      }
    }

    context.stroke();
    context.restore();
  }

  // The overlay sits under the current series in a thin dotted stroke with
  // small plain dots: it is context, and must not compete with the current
  // cycle's line, its dashed coverline or its ringed markers.
  function drawOverlaySeries(context, values, xForIndex, yForValue, color) {
    context.save();
    context.setLineDash(OVERLAY_DASH);
    context.strokeStyle = color;
    context.lineWidth = HAIRLINE_WIDTH;
    context.beginPath();
    var hasSegment = false;
    for (var index = 0; index < values.length; index++) {
      if (!isFiniteNumber(values[index])) {
        hasSegment = false;
        continue;
      }
      var x = xForIndex(index);
      var y = yForValue(values[index]);
      if (!hasSegment) {
        context.moveTo(x, y);
        hasSegment = true;
      } else {
        context.lineTo(x, y);
      }
    }
    context.stroke();
    context.setLineDash([]);
    context.fillStyle = color;
    for (var pointIndex = 0; pointIndex < values.length; pointIndex++) {
      if (!isFiniteNumber(values[pointIndex])) {
        continue;
      }
      context.beginPath();
      context.arc(xForIndex(pointIndex), yForValue(values[pointIndex]), OVERLAY_POINT_RADIUS, 0, Math.PI * 2);
      context.fill();
    }
    context.restore();
  }

  // A marker is a disc with a ring of the surface colour around it, so that a
  // point stays readable where the series line passes underneath it. Only a
  // logged value gets one: an unlogged day is a gap in the series.
  function drawValuePoints(context, values, xForIndex, yForValue, color, ringColor, excluded, clampY) {
    for (var index = 0; index < values.length; index++) {
      if (!isFiniteNumber(values[index])) {
        continue;
      }

      var x = xForIndex(index);
      var y = yForValue(values[index]);

      if (excluded && excluded[index]) {
        // The axis ignores an excluded reading, so an outlier is held at the
        // plot edge; its true value is in the hover text and the table.
        drawExcludedPoint(context, x, clampY ? clampY(y) : y, MARKER_RADIUS, color, ringColor);
        continue;
      }

      context.beginPath();
      context.arc(x, y, MARKER_RADIUS, 0, Math.PI * 2);
      context.fillStyle = color;
      context.fill();

      context.save();
      context.setLineDash([]);
      context.beginPath();
      context.arc(x, y, MARKER_RADIUS + MARKER_RING_WIDTH / 2, 0, Math.PI * 2);
      context.strokeStyle = ringColor;
      context.lineWidth = MARKER_RING_WIDTH;
      context.stroke();
      context.restore();
    }
  }

  // A reading the shift check skipped: a hollow point between square
  // brackets, so it reads as recorded but set aside, not as a gap.
  function drawExcludedPoint(context, x, y, radius, color, surfaceColor) {
    var arm = radius + 4;
    var tick = 3;
    context.save();
    context.setLineDash([]);
    context.beginPath();
    context.arc(x, y, radius, 0, Math.PI * 2);
    context.fillStyle = surfaceColor;
    context.fill();
    context.strokeStyle = color;
    context.lineWidth = 1.5;
    context.stroke();

    context.beginPath();
    context.moveTo(x - arm + tick, y - arm);
    context.lineTo(x - arm, y - arm);
    context.lineTo(x - arm, y + arm);
    context.lineTo(x - arm + tick, y + arm);
    context.moveTo(x + arm - tick, y - arm);
    context.lineTo(x + arm, y - arm);
    context.lineTo(x + arm, y + arm);
    context.lineTo(x + arm - tick, y + arm);
    context.stroke();
    context.restore();
  }

  function drawVerticalMarker(context, padding, height, xForIndex, markerIndex, label, color, canvasWidth) {
    if (!isFiniteNumber(markerIndex)) {
      return;
    }

    var markerX = xForIndex(markerIndex);
    context.save();
    context.setLineDash([4, 4]);
    context.strokeStyle = color;
    context.lineWidth = 2;
    context.beginPath();
    context.moveTo(markerX, padding.top);
    context.lineTo(markerX, padding.top + height);
    context.stroke();
    context.restore();

    if (!label) {
      return;
    }

    context.fillStyle = color;
    context.font = chartFont(10);
    context.textBaseline = "top";
    var labelWidth = context.measureText(label).width;
    if (labelWidth > canvasWidth - 4) {
      context.font = chartFont((10 * (canvasWidth - 4)) / labelWidth);
      labelWidth = context.measureText(label).width;
    }
    // Right of the marker, else left of it, else pinned inside the canvas.
    if (markerX + 6 + labelWidth <= canvasWidth - 2) {
      context.textAlign = "left";
      context.fillText(label, markerX + 6, padding.top + 4);
    } else if (markerX - 6 - labelWidth >= 2) {
      context.textAlign = "right";
      context.fillText(label, markerX - 6, padding.top + 4);
    } else {
      context.textAlign = "right";
      context.fillText(label, canvasWidth - 2, padding.top + 4);
    }
  }

  var LABEL_GAP = 4;
  var Y_LABEL_MARGIN = 2;

  function drawXLabels(context, labels, xForIndex, canvasHeight, padding, color) {
    context.fillStyle = color;
    context.font = chartFont(12);
    context.textAlign = "center";
    context.textBaseline = "top";

    if (!labels.length) {
      return;
    }

    var widths = labels.map(function (label) {
      return context.measureText(label).width;
    });
    var collides = function (left, right) {
      return xForIndex(right) - xForIndex(left) < (widths[left] + widths[right]) / 2 + LABEL_GAP;
    };

    // The last day is always labelled. When it lands within a label of the
    // stepped one before it, that one gives way: an unmeasured pair read as
    // "1718". The step starts at the count-based one and grows until every
    // adjacent pair clears, so a wide label mid-axis cannot collide either.
    var lastIndex = labels.length - 1;
    var indexes = [lastIndex];
    for (var step = Math.max(1, Math.ceil(labels.length / MAX_VISIBLE_LABELS)); step <= lastIndex; step++) {
      var candidate = [];
      for (var index = 0; index < labels.length; index += step) {
        candidate.push(index);
      }
      if (candidate[candidate.length - 1] !== lastIndex) {
        if (collides(candidate[candidate.length - 1], lastIndex)) {
          candidate.pop();
        }
        candidate.push(lastIndex);
      }

      var clear = true;
      for (var pair = 1; pair < candidate.length && clear; pair++) {
        clear = !collides(candidate[pair - 1], candidate[pair]);
      }
      if (clear) {
        indexes = candidate;
        break;
      }
    }

    for (var position = 0; position < indexes.length; position++) {
      context.fillText(labels[indexes[position]], xForIndex(indexes[position]), canvasHeight - padding.bottom + 10);
    }
  }

  // Each cycle length is printed over its point while the labels fit side by
  // side; a denser series keeps every point and labels every step-th one (the
  // last always), so the summary line and the table stay the full record.
  function drawPointValueLabels(context, values, xForIndex, yForValue, color, minY) {
    var indexes = [];
    for (var index = 0; index < values.length; index++) {
      if (isFiniteNumber(values[index])) {
        indexes.push(index);
      }
    }
    if (!indexes.length) {
      return;
    }
    context.font = chartFont(12);
    var texts = values.map(function (value) {
      return isFiniteNumber(value) ? formatChartValue(value, "", 1, false) : "";
    });
    var fits = function (chosen) {
      for (var pair = 1; pair < chosen.length; pair++) {
        var left = chosen[pair - 1];
        var right = chosen[pair];
        var room = xForIndex(right) - xForIndex(left);
        var need = (context.measureText(texts[left]).width + context.measureText(texts[right]).width) / 2 + LABEL_GAP;
        if (room < need) {
          return false;
        }
      }
      return true;
    };
    var chosen = indexes;
    for (var step = 1; step <= indexes.length; step++) {
      chosen = [];
      for (var position = 0; position < indexes.length; position += step) {
        chosen.push(indexes[position]);
      }
      var last = indexes[indexes.length - 1];
      if (chosen[chosen.length - 1] !== last) {
        if (chosen.length > 1 && !fits([chosen[chosen.length - 1], last])) {
          chosen.pop();
        }
        chosen.push(last);
      }
      if (fits(chosen)) {
        break;
      }
    }
    context.fillStyle = color;
    context.textAlign = "center";
    context.textBaseline = "bottom";
    for (var drawn = 0; drawn < chosen.length; drawn++) {
      var pointIndex = chosen[drawn];
      var y = Math.max(minY, yForValue(values[pointIndex]) - MARKER_RADIUS - 6);
      context.fillText(texts[pointIndex], xForIndex(pointIndex), y);
    }
  }

  function drawYLabels(context, ticks, padding, yForValue, valueSuffix, valueDecimals, color) {
    context.fillStyle = color;
    context.font = chartFont(Y_LABEL_FONT_SIZE);
    context.textAlign = "right";
    context.textBaseline = "middle";

    for (var index = ticks.length - 1; index >= 0; index--) {
      context.fillText(
        formatChartValue(ticks[index], valueSuffix, valueDecimals, true),
        padding.left - 8,
        yForValue(ticks[index])
      );
    }
  }

  // nearestChartIndex resolves a pointer position, expressed in the chart's own
  // coordinate space, to the index of the closest plotted day.
  //
  // Every index is a candidate, including one whose value is a gap. Snapping to
  // the nearest *reading* instead would report a temperature under a day that
  // has none — the crosshair would silently move the value onto a neighbouring
  // day, which is the one thing this chart's null handling exists to prevent.
  // A gap resolves to itself and the tooltip says there is no reading.
  function nearestChartIndex(x, count, xForIndex) {
    if (!isFiniteNumber(x) || !(count > 0)) {
      return -1;
    }

    var nearest = 0;
    var nearestDistance = Infinity;
    for (var index = 0; index < count; index++) {
      var distance = Math.abs(xForIndex(index) - x);
      if (distance < nearestDistance) {
        nearestDistance = distance;
        nearest = index;
      }
    }
    return nearest;
  }

  // The pointer arrives in CSS pixels relative to the viewport; the chart is
  // drawn in the coordinate space createCanvas sized, which the stylesheet then
  // stretches to the shell. Measuring the canvas box each time keeps the two in
  // step across a resize without re-reading layout state that could be stale.
  function chartPointerX(state, clientX) {
    var rect = state.canvas.getBoundingClientRect();
    var scale = rect.width > 0 ? state.width / rect.width : 1;
    return (clientX - rect.left) * scale;
  }

  function appendHoverLine(tooltip, hook) {
    var line = document.createElement("div");
    line.className = "chart-tooltip-line";
    line.setAttribute(hook, "");
    tooltip.appendChild(line);
    return line;
  }

  function createHoverLayer(container) {
    var layer = document.createElement("div");
    layer.className = "chart-hover-layer";
    // The layer paints the same values the table twin lists, so it adds
    // nothing to the accessibility tree — exactly like the canvas it sits on.
    layer.setAttribute("aria-hidden", "true");

    var crosshair = document.createElement("div");
    crosshair.className = "chart-crosshair";
    layer.appendChild(crosshair);

    var tooltip = document.createElement("div");
    tooltip.className = "chart-tooltip";
    tooltip.setAttribute("data-chart-tooltip", "");
    layer.appendChild(tooltip);

    container.appendChild(layer);

    return {
      layer: layer,
      tooltip: tooltip,
      dayLine: appendHoverLine(tooltip, "data-chart-tooltip-day"),
      dateLine: appendHoverLine(tooltip, "data-chart-tooltip-date"),
      valueLine: appendHoverLine(tooltip, "data-chart-tooltip-value")
    };
  }

  function hoverDayText(state, index) {
    var label = state.labels[index];
    return state.dayLabel ? state.dayLabel + " " + label : label;
  }

  // The reading the server already rendered wins; formatting it again here is
  // only the fallback for a payload that carries no text column.
  function hoverValueText(state, index) {
    var rendered = index < state.valueTexts.length ? state.valueTexts[index] : "";
    var reason = state.excluded && index < state.excluded.length ? state.excluded[index] : "";
    var text;
    if (rendered) {
      text = rendered + String(state.valueSuffix || "");
    } else {
      var value = state.values[index];
      if (!isFiniteNumber(value)) {
        return state.emptyValueText;
      }
      text = formatChartValue(value, state.valueSuffix, state.valueDecimals);
    }
    return reason ? "[" + text + "] (" + reason + ")" : text;
  }

  function showChartHover(container, index) {
    var state = container.chartHoverState;
    if (!state || index < 0 || index >= state.labels.length) {
      return;
    }

    var fraction = state.xForIndex(index) / state.width;
    state.layer.style.setProperty("--chart-hover-x", fraction * 100 + "%");
    state.dayLine.textContent = hoverDayText(state, index);

    var date = index < state.dates.length ? state.dates[index] : "";
    state.dateLine.textContent = date;
    state.dateLine.hidden = date === "";
    state.valueLine.textContent = hoverValueText(state, index);

    state.tooltip.classList.toggle("chart-tooltip-start", fraction < TOOLTIP_START_FRACTION);
    state.tooltip.classList.toggle("chart-tooltip-end", fraction > TOOLTIP_END_FRACTION);
    state.layer.classList.add("chart-hover-visible");
    container.setAttribute("data-chart-hover-index", String(index));
  }

  function hideChartHover(container) {
    var state = container ? container.chartHoverState : null;
    if (!state) {
      return;
    }
    state.layer.classList.remove("chart-hover-visible");
    container.removeAttribute("data-chart-hover-index");
  }

  // hideEveryChartHover closes every open readout except the one on the chart
  // that holds `keepAround` — the element a dismissing gesture landed on.
  function hideEveryChartHover(keepAround) {
    var charts = document.querySelectorAll(CHART_SELECTOR);
    for (var index = 0; index < charts.length; index++) {
      if (keepAround && charts[index].contains(keepAround)) {
        continue;
      }
      hideChartHover(charts[index]);
    }
  }

  // The hit surface is the whole chart shell, not a disc per point: a shell is
  // at least 240 x 190 px and every horizontal position resolves to a day, so
  // there is no target to miss and no dead zone between points — which is what
  // the 24 px minimum protects against. Pointer events cover mouse, pen and
  // touch alike, so a tap opens the same readout a hover does.
  function bindChartHoverListeners(container) {
    if (container.chartHoverBound) {
      return;
    }
    container.chartHoverBound = true;

    var track = function (event) {
      var state = container.chartHoverState;
      if (!state) {
        return;
      }
      var pointerX = chartPointerX(state, event.clientX);
      showChartHover(container, nearestChartIndex(pointerX, state.labels.length, state.xForIndex));
    };

    // True from a press until the pointer moves without touching.
    var tapped = false;
    container.addEventListener("pointermove", function (event) {
      if (event.buttons === 0) {
        tapped = false;
      }
      track(event);
    });
    container.addEventListener("pointerdown", function (event) {
      tapped = true;
      track(event);
    });
    // A finger that lifts leaves the chart in the same instant; only a pointer
    // that hovers has gone elsewhere, and a pen does either. The readout of a
    // tap is closed by a tap elsewhere, by Escape, or by pointercancel when the
    // contact was a scroll.
    container.addEventListener("pointerleave", function (event) {
      if (tapped && event.pointerType !== "mouse") {
        return;
      }
      hideChartHover(container);
    });
    container.addEventListener("pointercancel", function () {
      hideChartHover(container);
    });
  }

  function setupChartHover(container, state) {
    var layer = createHoverLayer(container);
    state.layer = layer.layer;
    state.tooltip = layer.tooltip;
    state.dayLine = layer.dayLine;
    state.dateLine = layer.dateLine;
    state.valueLine = layer.valueLine;

    // The crosshair spans the plot box, not the whole shell: below it are the
    // day labels, which the hairline would otherwise strike through.
    state.layer.style.setProperty("--chart-plot-top", (state.padding.top / state.height) * 100 + "%");
    state.layer.style.setProperty("--chart-plot-height", (state.innerHeight / state.height) * 100 + "%");

    container.chartHoverState = state;
    bindChartHoverListeners(container);
    hideChartHover(container);
  }

  function drawChart(container) {
    if (!container) {
      return;
    }
    container.chartHoverState = null;

    var emptyText = container.getAttribute("data-empty-text") || "Not enough cycle data yet.";
    var valueSuffix = container.getAttribute("data-value-suffix");
    if (valueSuffix === null) {
      valueSuffix = container.getAttribute("data-days-suffix") || "d";
    }
    // A chart whose legend already names the unit draws bare axis numbers.
    var axisSuffix = container.hasAttribute("data-axis-suffix") ? container.getAttribute("data-axis-suffix") : valueSuffix;
    var decimalsAttribute = container.getAttribute("data-value-decimals");
    var valueDecimals = decimalsAttribute === null ? 1 : Number(decimalsAttribute);
    if (!isFiniteNumber(valueDecimals)) {
      valueDecimals = 1;
    }
    var errorText = container.getAttribute("data-error-text") || "Unable to render chart.";
    var baselineLabel = container.getAttribute("data-baseline-label");
    if (baselineLabel === null) {
      baselineLabel = "Baseline";
    }
    var chartData = parseChartData(container);

    container.textContent = "";

    if (!chartData) {
      renderMessage(container, errorText);
      return;
    }

    var hasBaseline = isFiniteNumber(chartData.baseline);
    if (!numericValues(chartData.values).length && !hasBaseline) {
      renderMessage(container, emptyText);
      return;
    }

    var size = getContainerSize(container);
    var canvasBundle = createCanvas(container, size);
    if (!canvasBundle) {
      renderMessage(container, errorText);
      return;
    }
    var context = canvasBundle.context;
    textScale = readTextScale();
    var padding = {
      top: Math.round(26 * textScale),
      right: 22,
      bottom: Math.round(40 * textScale),
      left: Math.round(46 * textScale)
    };
    var isFahrenheitUnit = container.getAttribute("data-value-unit") === "fahrenheit";
    var overlay = chartData.previous && container.hasAttribute(OVERLAY_ATTRIBUTE) ? chartData.previous : null;
    // A reading the shift check set aside neither joins the line nor sets the
    // axis; with nothing but excluded readings they are all there is to draw.
    var plotValues = withoutExcluded(chartData.values, chartData.excluded);
    if (!numericValues(plotValues).length) {
      plotValues = chartData.values;
    }
    var overlayReadings = overlay;
    if (overlay) {
      overlay = withoutExcluded(overlay, chartData.previousExcluded);
    }
    var domainValues = overlay ? plotValues.concat(overlay) : plotValues;
    var domain = createDomain(domainValues, chartData.baseline, chartData.kind, isFahrenheitUnit);

    if (!domain) {
      renderMessage(container, emptyText);
      return;
    }

    var ticks = domainTicks(domain);
    // A reading may carry more precision than the axis needs (°F to the
    // hundredth on a 0.4 step), so a chart may fix its tick precision apart.
    var tickDecimalsAttribute = container.getAttribute("data-tick-decimals");
    var tickDecimals = tickDecimalsAttribute === null ? valueDecimals : Number(tickDecimalsAttribute);
    if (!isFiniteNumber(tickDecimals)) {
      tickDecimals = valueDecimals;
    }
    if (decimalsAttribute === null && tickDecimalsAttribute === null) {
      tickDecimals = 0;
      while (tickDecimals < 2 && ticks.some(function (tick) { return Number(tick.toFixed(tickDecimals)) !== tick; })) {
        tickDecimals++;
      }
    }

    // The gutter follows the widest tick, so a three-digit °F label is not cut.
    context.font = chartFont(Y_LABEL_FONT_SIZE);
    for (var tickIndex = 0; tickIndex < ticks.length; tickIndex++) {
      var tickWidth = context.measureText(formatChartValue(ticks[tickIndex], axisSuffix, tickDecimals, true)).width;
      padding.left = Math.max(padding.left, Math.ceil(tickWidth) + 8 + Y_LABEL_MARGIN);
    }
    var innerWidth = size.width - padding.left - padding.right;
    var innerHeight = size.height - padding.top - padding.bottom;

    var xForIndex = function (index) {
      if (chartData.labels.length <= 1) {
        return padding.left + innerWidth / 2;
      }
      if (chartData.kind === "bar") {
        return padding.left + ((index + 0.5) * innerWidth) / chartData.labels.length;
      }
      return padding.left + (index * innerWidth) / (chartData.labels.length - 1);
    };

    var yForValue = function (value) {
      var ratio = (value - domain.min) / (domain.max - domain.min);
      return padding.top + innerHeight - ratio * innerHeight;
    };

    var colors = {
      grid: cssVar("--chart-grid", "rgba(172, 136, 96, 0.26)"),
      line: cssVar("--chart-line", "#783eb0"),
      dot: cssVar("--chart-dot", "#783eb0"),
      baseline: cssVar("--chart-baseline", "#8b7e8d"),
      label: cssVar("--text-muted", "#9b8b7a"),
      value: cssVar("--text-primary", "#332339"),
      overlay: cssVar("--chart-overlay", cssVar("--text-muted", "#9b8b7a")),
      surface: cssVar("--bg-card", "#ffffff")
    };
    if (printing) {
      colors = PRINT_COLORS;
    }

    context.clearRect(0, 0, size.width, size.height);
    drawGrid(context, padding, innerWidth, ticks, yForValue, colors.grid);

    if (hasBaseline) {
      var obstacles = [];
      for (var plotIndex = 0; plotIndex < chartData.values.length; plotIndex++) {
        if (isFiniteNumber(chartData.values[plotIndex])) {
          var obstacleY = Math.min(padding.top + innerHeight, Math.max(padding.top, yForValue(chartData.values[plotIndex])));
          obstacles.push({ x: xForIndex(plotIndex), y: obstacleY });
          // The cycle-length points carry their value above the marker, and
          // the reference label must not land on that number either.
          if (chartData.kind === "bar") {
            obstacles.push({ x: xForIndex(plotIndex), y: obstacleY - MARKER_RADIUS - Math.round(12 * textScale) });
          }
        }
      }
      var markerX = isFiniteNumber(chartData.markerIndex) ? xForIndex(chartData.markerIndex) : null;
      // The stretches of the data line itself, a gap in the series ending one.
      var lineSegments = [];
      for (var lineIndex = 1; lineIndex < plotValues.length; lineIndex++) {
        if (isFiniteNumber(plotValues[lineIndex - 1]) && isFiniteNumber(plotValues[lineIndex])) {
          lineSegments.push({
            x1: xForIndex(lineIndex - 1),
            y1: yForValue(plotValues[lineIndex - 1]),
            x2: xForIndex(lineIndex),
            y2: yForValue(plotValues[lineIndex])
          });
        }
      }
      drawBaseline(context, padding, innerWidth, innerHeight, yForValue, chartData.baseline, baselineLabel, valueSuffix, valueDecimals, colors.baseline, obstacles, markerX, lineSegments);
    }

    var clampToPlot = function (y) {
      return Math.min(padding.top + innerHeight, Math.max(padding.top, y));
    };
    if (overlay) {
      drawOverlaySeries(context, overlay, xForIndex, yForValue, colors.overlay);
      for (var overlayIndex = 0; overlayIndex < overlayReadings.length; overlayIndex++) {
        if (chartData.previousExcluded[overlayIndex] && isFiniteNumber(overlayReadings[overlayIndex])) {
          var overlayY = clampToPlot(yForValue(overlayReadings[overlayIndex]));
          drawExcludedPoint(context, xForIndex(overlayIndex), overlayY, OVERLAY_EXCLUDED_RADIUS, colors.overlay, colors.surface);
        }
      }
    }

    // Both series are drawn as points on a connecting line. Cycle lengths used
    // to be bars, and bar length encodes magnitude — which forces a zero-based
    // axis, where 28 d and 29 d are the same full-height bar. Position encoding
    // carries the same values honestly on a domain that separates them.
    drawValueLine(
      context,
      plotValues,
      xForIndex,
      yForValue,
      colors.line,
      SERIES_LINE_WIDTH
    );
    drawValuePoints(context, chartData.values, xForIndex, yForValue, colors.dot, colors.surface, chartData.excluded, clampToPlot);
    if (chartData.kind === "bar") {
      drawPointValueLabels(context, chartData.values, xForIndex, yForValue, colors.value, Math.round(14 * textScale));
    }

    if (isFiniteNumber(chartData.markerIndex)) {
      drawVerticalMarker(context, padding, innerHeight, xForIndex, chartData.markerIndex, chartData.markerLabel, colors.baseline, size.width);
    }
    drawXLabels(context, chartData.labels, xForIndex, size.height, padding, colors.label);
    drawYLabels(context, ticks, padding, yForValue, axisSuffix, tickDecimals, colors.label);

    if (container.hasAttribute(HOVER_ATTRIBUTE)) {
      setupChartHover(container, {
        canvas: canvasBundle.canvas,
        labels: chartData.labels,
        values: chartData.values,
        dates: chartData.dates,
        valueTexts: chartData.valueTexts,
        excluded: chartData.excluded,
        width: size.width,
        height: size.height,
        padding: padding,
        innerHeight: innerHeight,
        xForIndex: xForIndex,
        valueSuffix: valueSuffix,
        valueDecimals: valueDecimals,
        dayLabel: container.getAttribute("data-hover-day-label") || "",
        emptyValueText: container.getAttribute("data-hover-empty-text") || ""
      });
    }
  }

  function renderCharts(root) {
    var scope = root && root.querySelectorAll ? root : document;
    if (scope !== document && scope.matches && scope.matches(CHART_SELECTOR)) {
      drawChart(scope);
    }

    var charts = scope.querySelectorAll(CHART_SELECTOR);
    for (var index = 0; index < charts.length; index++) {
      drawChart(charts[index]);
    }
  }

  function readOverlayPreference() {
    try {
      return window.localStorage.getItem(OVERLAY_STORAGE_KEY) === "on";
    } catch {
      return false;
    }
  }

  function writeOverlayPreference(visible) {
    try {
      window.localStorage.setItem(OVERLAY_STORAGE_KEY, visible ? "on" : "off");
    } catch {
      // Storage may be refused (a private window); the choice then lasts
      // this view only.
    }
  }

  function overlayChartFor(toggle) {
    var id = toggle.getAttribute("data-chart-overlay-toggle");
    return id ? document.getElementById(id) : null;
  }

  function setOverlayVisible(chart, visible) {
    if (visible) {
      chart.setAttribute(OVERLAY_ATTRIBUTE, "");
    } else {
      chart.removeAttribute(OVERLAY_ATTRIBUTE);
    }
  }

  // The toggle ships hidden: with no script there is no canvas to lay the
  // overlay on. Binding it restores the remembered choice before the paint.
  function bindOverlayToggles(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var toggles = scope.querySelectorAll(OVERLAY_TOGGLE_SELECTOR);
    var visible = readOverlayPreference();
    for (var index = 0; index < toggles.length; index++) {
      var chart = overlayChartFor(toggles[index]);
      if (!chart) {
        continue;
      }
      toggles[index].checked = visible;
      setOverlayVisible(chart, visible);
      var control = toggles[index].closest("[data-chart-overlay-control]");
      if (control) {
        control.hidden = false;
      }
    }
  }

  document.addEventListener("change", function (event) {
    var toggle = event && event.target;
    if (!toggle || typeof toggle.matches !== "function" || !toggle.matches(OVERLAY_TOGGLE_SELECTOR)) {
      return;
    }
    var chart = overlayChartFor(toggle);
    if (!chart) {
      return;
    }
    setOverlayVisible(chart, toggle.checked);
    writeOverlayPreference(toggle.checked);
    drawChart(chart);
  });

  var resizeTimer = null;
  function scheduleRender() {
    if (resizeTimer !== null) {
      clearTimeout(resizeTimer);
    }
    resizeTimer = setTimeout(function () {
      renderCharts(document);
    }, RESIZE_DEBOUNCE_MS);
  }

  window.addEventListener("DOMContentLoaded", function () {
    bindOverlayToggles(document);
    renderCharts(document);
  });

  window.addEventListener("resize", scheduleRender);

  // The print pass is synchronous: the page is laid out for paper right after
  // beforeprint returns, so a debounced repaint would miss it.
  function setPrinting(value) {
    if (printing === value) {
      return;
    }
    printing = value;
    renderCharts(document);
  }
  window.addEventListener("beforeprint", function () {
    setPrinting(true);
  });
  window.addEventListener("afterprint", function () {
    setPrinting(false);
  });

  // The canvas takes its ink from CSS variables read at draw time, so a theme
  // change needs a repaint to reach it: the system scheme through the media
  // query, an in-app choice through data-theme on <html>.
  if (typeof window.matchMedia === "function") {
    var colorScheme = window.matchMedia("(prefers-color-scheme: dark)");
    if (colorScheme && typeof colorScheme.addEventListener === "function") {
      colorScheme.addEventListener("change", scheduleRender);
    } else if (colorScheme && typeof colorScheme.addListener === "function") {
      colorScheme.addListener(scheduleRender);
    }
  }
  if (typeof MutationObserver === "function") {
    // applyTheme rewrites data-theme with the value it already holds on every
    // load; only a changed value has new ink to paint.
    var paintedTheme = document.documentElement.getAttribute("data-theme");
    new MutationObserver(function () {
      var theme = document.documentElement.getAttribute("data-theme");
      if (theme !== paintedTheme) {
        paintedTheme = theme;
        scheduleRender();
      }
    }).observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme"]
    });
  }

  // A touch readout has no pointerleave to end it, so it is dismissed the two
  // ways a transient overlay is expected to be: by touching elsewhere, and by
  // Escape. Escape also gets a keyboard user out of a readout they opened with
  // a pointer — the chart itself takes no focus, so there is nothing to trap.
  document.addEventListener("pointerdown", function (event) {
    hideEveryChartHover(event.target);
  });

  document.addEventListener("keydown", function (event) {
    if (event.key === "Escape" || event.key === "Esc") {
      hideEveryChartHover(null);
    }
  });

  // htmx 4 names the swap target in its request context, and dispatches the
  // event on document when an outerHTML swap removed the node it names.
  document.addEventListener("htmx:after:swap", function (event) {
    var ctx = event && event.detail ? event.detail.ctx : null;
    var target = ctx && ctx.target && ctx.target.nodeType === 1 ? ctx.target : null;
    if (target && !target.isConnected) {
      target = target.id ? document.getElementById(target.id) : null;
    }
    bindOverlayToggles(document);
    renderCharts(target || document);
  });
})();
