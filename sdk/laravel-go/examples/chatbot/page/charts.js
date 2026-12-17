"use strict";

// Charts drawn as SVG, with nothing to install. Each one has a crosshair or a
// tooltip that tells its values, and the same numbers as a table under it.

const SVG = "http://www.w3.org/2000/svg";

function svg(tag, attrs = {}, ...children) {
  const node = document.createElementNS(SVG, tag);
  for (const [name, value] of Object.entries(attrs)) if (value !== undefined && value !== null) node.setAttribute(name, value);
  node.append(...children.flat(Infinity).filter((child) => child !== null && child !== undefined));
  return node;
}

// ticks returns about four round numbers from 0 to at least top.
function ticks(top) {
  if (!(top > 0)) top = 1;
  const rough = top / 4;
  const power = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * power).find((s) => s >= rough);
  const values = [0];
  while (values.at(-1) < top - step * 1e-9) values.push(values.at(-1) + step);
  return values;
}

const clockTime = (time) => new Date(time).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
const dayTime = (time) => new Date(time).toLocaleString(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

const HEIGHT = 220, LEFT = 56, TOP = 10, BOTTOM = 26;

// table lists the points, newest first, for whoever would rather read numbers.
function numbersTable(points, series, format, label) {
  const details = el("details", {}, el("summary", {}, "Show the numbers"));
  details.addEventListener("toggle", () => {
    details.querySelector("div")?.remove();
    if (!details.open) return;
    const rows = points.filter((p) => series.some((s) => p[s.key] !== null && p[s.key] !== undefined)).reverse();
    details.append(el("div", {}, el("table", {},
      el("thead", {}, el("tr", {}, el("th", {}, "Time"), series.map((s) => el("th", {}, s.name)))),
      el("tbody", {}, rows.map((p) => el("tr", {}, el("td", {}, label(p.time)),
        series.map((s) => el("td", {}, p[s.key] === null || p[s.key] === undefined ? "-" : format(p[s.key])))))))));
  });
  return details;
}

// lineChart draws series over time. Its update method draws new points in the
// same chart, so that a page that refreshes keeps what the reader opened.
//
// series: [{ key, name, color, dashed }], points: [{ time, [key]: number or null }]
function lineChart({ title, note, series, format, ceiling, label = clockTime, empty = "Nothing to show yet." }) {
  const plot = el("div", { class: "plot" });
  const tip = el("div", { class: "tip", hidden: true });
  const legend = series.length > 1 ? el("div", { class: "legend quiet" },
    series.map((s) => el("span", { class: s.dashed ? "dashed" : undefined, style: `--c:${s.color}` }, s.name))) : null;
  const tableSlot = el("div", {});
  const figure = el("figure", { class: "chart" }, el("h3", {}, title), note ? el("p", { class: "quiet" }, note) : null, legend, plot, tableSlot);
  let points = [];

  function draw() {
    const width = plot.clientWidth;
    if (!width) return;
    const values = points.flatMap((p) => series.map((s) => p[s.key])).filter((v) => v !== null && v !== undefined);
    if (!values.length) {
      plot.replaceChildren(el("p", { class: "quiet", style: `height:${HEIGHT}px;display:grid;place-items:center;border-bottom:1px solid var(--line)` }, empty));
      return;
    }
    const right = series.length > 1 ? 78 : 16;
    const scale = ticks(Math.max(ceiling ?? 0, ...values) * (ceiling ? 1 : 1.08));
    const top = scale.at(-1);
    const n = points.length;
    const x = (i) => LEFT + (n < 2 ? 0 : (i * (width - LEFT - right)) / (n - 1));
    const y = (v) => TOP + (HEIGHT - TOP - BOTTOM) * (1 - v / top);

    const grid = scale.map((v) => [
      svg("line", { class: v === 0 ? "baseline" : "gridline", x1: LEFT, x2: width - right, y1: y(v), y2: y(v) }),
      svg("text", { x: LEFT - 8, y: y(v) + 4, "text-anchor": "end" }, v === 0 ? "0" : format(v)),
    ]);
    const marks = [0, Math.floor((n - 1) / 2), n - 1].filter((i, at, all) => all.indexOf(i) === at);
    const times = marks.map((i, at) => svg("text", { x: x(i), y: HEIGHT - 6, "text-anchor": ["start", "middle", "end"][marks.length === 1 ? 0 : at * (2 / (marks.length - 1))] }, label(points[i].time)));

    const lines = series.map((s) => {
      let d = "", pen = false;
      points.forEach((p, i) => {
        const v = p[s.key];
        if (v === null || v === undefined) return (pen = false);
        d += `${pen ? "L" : "M"}${x(i).toFixed(1)},${y(v).toFixed(1)}`;
        pen = true;
      });
      return svg("path", { d, fill: "none", stroke: s.color, "stroke-width": 2, "stroke-linejoin": "round", "stroke-linecap": "round", "stroke-dasharray": s.dashed ? "5 4" : undefined });
    });

    // Each series is named at its end, moved apart where the ends are close.
    const ends = series.length < 2 ? [] : series.map((s) => {
      const i = points.findLastIndex((p) => p[s.key] !== null && p[s.key] !== undefined);
      return i < 0 ? null : { s, i, y: y(points[i][s.key]) };
    }).filter(Boolean).sort((a, b) => a.y - b.y);
    for (let k = 1; k < ends.length; k++) ends[k].y = Math.max(ends[k].y, ends[k - 1].y + 14);
    // ...and kept above the times along the bottom.
    for (let k = ends.length - 1, floor = HEIGHT - BOTTOM - 6; k >= 0; k--, floor -= 14) ends[k].y = Math.min(ends[k].y, floor);
    const names = ends.map((e) => svg("text", { class: "end", x: x(e.i) + 8, y: e.y + 4 }, e.s.name));

    const cross = svg("line", { class: "cross", y1: TOP, y2: HEIGHT - BOTTOM, visibility: "hidden" });
    const dots = series.map((s) => svg("circle", { r: 4, fill: s.color, stroke: "var(--paper)", "stroke-width": 2, visibility: "hidden" }));
    const hit = svg("rect", { x: LEFT, y: 0, width: Math.max(width - LEFT - right, 1), height: HEIGHT, fill: "transparent" });
    const show = (event) => {
      const box = plot.getBoundingClientRect();
      const i = Math.max(0, Math.min(n - 1, Math.round(((event.clientX - box.left - LEFT) / (width - LEFT - right)) * (n - 1))));
      cross.setAttribute("x1", x(i));
      cross.setAttribute("x2", x(i));
      cross.setAttribute("visibility", "visible");
      series.forEach((s, k) => {
        const v = points[i][s.key];
        dots[k].setAttribute("visibility", v === null || v === undefined ? "hidden" : "visible");
        if (v !== null && v !== undefined) {
          dots[k].setAttribute("cx", x(i));
          dots[k].setAttribute("cy", y(v));
        }
      });
      tip.replaceChildren(el("b", {}, label(points[i].time)), series.map((s) => el("div", {},
        el("span", {}, el("i", { style: `--c:${s.color}` }), s.name), el("span", {}, points[i][s.key] === null || points[i][s.key] === undefined ? "-" : format(points[i][s.key])))));
      tip.hidden = false;
      const left = x(i) + 14 + tip.offsetWidth > width ? x(i) - 14 - tip.offsetWidth : x(i) + 14;
      tip.style.left = `${Math.max(0, left)}px`;
      tip.style.top = `${TOP}px`;
    };
    const hide = () => {
      tip.hidden = true;
      cross.setAttribute("visibility", "hidden");
      dots.forEach((dot) => dot.setAttribute("visibility", "hidden"));
    };
    hit.addEventListener("pointermove", show);
    hit.addEventListener("pointerdown", show);
    hit.addEventListener("pointerleave", hide);

    const described = `${title}: ${series.map((s) => {
      const last = points.findLast((p) => p[s.key] !== null && p[s.key] !== undefined);
      return last ? `${s.name} ${format(last[s.key])} at the end` : `${s.name} has no value`;
    }).join(", ")}.`;
    plot.replaceChildren(svg("svg", { viewBox: `0 0 ${width} ${HEIGHT}`, height: HEIGHT, role: "img", "aria-label": described },
      grid, times, lines, names, cross, dots, hit), tip);
  }

  new ResizeObserver(draw).observe(plot);
  return {
    node: figure,
    update(next) {
      points = next;
      const open = tableSlot.querySelector("details")?.open;
      const table = numbersTable(points, series, format, label);
      tableSlot.replaceChildren(table);
      if (open) table.open = true;
      draw();
    },
  };
}

// columnChart draws one column for each point, made of up to two stacked parts.
function columnChart({ title, note, series, format, label = dayTime }) {
  const plot = el("div", { class: "plot" });
  const tip = el("div", { class: "tip", hidden: true });
  const legend = series.length > 1 ? el("div", { class: "legend quiet" }, series.map((s) => el("span", { style: `--c:${s.color}` }, s.name))) : null;
  const tableSlot = el("div", {});
  const figure = el("figure", { class: "chart" }, el("h3", {}, title), note ? el("p", { class: "quiet" }, note) : null, legend, plot, tableSlot);
  let points = [];

  function draw() {
    const width = plot.clientWidth;
    if (!width || !points.length) return;
    const total = (p) => series.reduce((sum, s) => sum + (p[s.key] ?? 0), 0);
    const scale = ticks(Math.max(...points.map(total)) * 1.05);
    const top = scale.at(-1);
    const right = 8;
    const slot = (width - LEFT - right) / points.length;
    const gap = slot > 6 ? 2 : 1;
    const y = (v) => TOP + (HEIGHT - TOP - BOTTOM) * (1 - v / top);
    const grid = scale.map((v) => [
      svg("line", { class: v === 0 ? "baseline" : "gridline", x1: LEFT, x2: width - right, y1: y(v), y2: y(v) }),
      svg("text", { x: LEFT - 8, y: y(v) + 4, "text-anchor": "end" }, format(v)),
    ]);
    const columns = points.map((p, i) => {
      let base = 0;
      const parts = series.map((s, k) => {
        const v = p[s.key] ?? 0;
        if (!v) return null;
        const y0 = y(base), y1 = y(base + v);
        base += v;
        // A surface gap of two pixels between the parts.
        const h = Math.max(y0 - y1 - (k > 0 ? 2 : 0), 1);
        return svg("rect", { x: LEFT + i * slot + gap / 2, y: y0 - (k > 0 ? 2 : 0) - h, width: Math.max(slot - gap, 1), height: h, rx: Math.min(2, slot / 4), fill: s.color });
      });
      const hit = svg("rect", { x: LEFT + i * slot, y: TOP, width: slot, height: HEIGHT - TOP - BOTTOM, fill: "transparent" });
      const show = () => {
        tip.replaceChildren(el("b", {}, label(p.time)), series.map((s) => el("div", {},
          el("span", {}, el("i", { style: `--c:${s.color}` }), s.name), el("span", {}, format(p[s.key] ?? 0)))));
        tip.hidden = false;
        const at = LEFT + (i + 0.5) * slot;
        tip.style.left = `${Math.max(0, at + 12 + tip.offsetWidth > width ? at - 12 - tip.offsetWidth : at + 12)}px`;
        tip.style.top = `${TOP}px`;
      };
      hit.addEventListener("pointermove", show);
      hit.addEventListener("pointerdown", show);
      hit.addEventListener("pointerleave", () => { tip.hidden = true; });
      return [parts, hit];
    });
    const n = points.length;
    const marks = [0, Math.floor((n - 1) / 2), n - 1].filter((i, at, all) => all.indexOf(i) === at);
    const times = marks.map((i, at) => svg("text", { x: LEFT + (i + 0.5) * slot, y: HEIGHT - 6,
      "text-anchor": ["start", "middle", "end"][marks.length === 1 ? 1 : at * (2 / (marks.length - 1))] }, label(points[i].time)));
    const most = Math.max(...points.map(total));
    plot.replaceChildren(svg("svg", { viewBox: `0 0 ${width} ${HEIGHT}`, height: HEIGHT, role: "img",
      "aria-label": `${title}: at most ${format(most)} in one column.` }, grid, columns, times), tip);
  }

  new ResizeObserver(draw).observe(plot);
  return {
    node: figure,
    update(next) {
      points = next;
      tableSlot.replaceChildren(numbersTable(points, series, format, label));
      draw();
    },
  };
}

// countList shows how often each name came up, as a bar per name.
function countList(title, rows, name = (key) => key) {
  const most = Math.max(...rows.map((r) => r.turns), 1);
  const all = rows.reduce((sum, r) => sum + r.turns, 0);
  return el("div", {}, el("h3", {}, title), rows.length ? el("ul", { class: "count-list" }, rows.map((r) => el("li", {},
    el("span", { class: "name", title: name(r.key) }, name(r.key)),
    el("span", { class: "n" }, `${r.turns.toLocaleString()} (${Math.round((100 * r.turns) / all)}%)`),
    el("span", { class: "meter", "aria-hidden": "true" }, el("i", { style: `width:${(100 * r.turns) / most}%` })))))
    : el("p", { class: "quiet" }, "Nobody yet."));
}
