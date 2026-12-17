"use strict";

// The Dashboard: everything the agent answered over a period, read back from
// the spans in MongoDB. Who asked, from which device and country, how fast the
// answers came, which models and tools did the work, and what it cost.

const DASHBOARD_PERIODS = { 1: "Last hour", 24: "24 hours", 168: "7 days", 720: "30 days" };
let dashboardHours = 24;

const regionName = (() => {
  const names = new Intl.DisplayNames(undefined, { type: "region" });
  return (code) => {
    if (!code || code === "unknown") return "Unknown";
    try {
      return names.of(code);
    } catch {
      return code;
    }
  };
})();

const capital = (text) => (!text || text === "unknown" ? "Unknown" : text[0].toUpperCase() + text.slice(1));
const known = (text) => (!text || text === "unknown" ? "Unknown" : text);

function dashboardPage(view) {
  const page = el("div", { class: "page" });
  view.append(page);
  let latest = 0;

  async function load() {
    const mine = ++latest;
    const head = el("div", { class: "bar-top" }, el("h2", {}, "Dashboard"),
      choice("Period", DASHBOARD_PERIODS, dashboardHours, (key) => { dashboardHours = Number(key); load(); }),
      el("button", { class: "plain", type: "button", onclick: load }, "Refresh"));
    page.replaceChildren(head, el("p", { class: "quiet" }, "Adding up the spans in MongoDB."));
    let o;
    try {
      o = await api("overview?" + new URLSearchParams({ hours: dashboardHours }));
    } catch (error) {
      if (mine === latest) page.replaceChildren(head, el("p", { class: "wrong" }, error.message));
      return;
    }
    if (mine !== latest) return;
    if (!o.turns) {
      page.replaceChildren(head, el("p", {}, "No questions in this period. Ask the agent something on the Chat page, or run a load test."));
      return;
    }
    const failed = o.series.reduce((sum, p) => sum + p.failed, 0);
    page.replaceChildren(head, numbers({
      "Questions": o.turns.toLocaleString(),
      "Failed": el("span", { class: failed ? "wrong" : undefined }, failed.toLocaleString(),
        el("small", {}, failed ? `${((100 * failed) / o.turns).toFixed(failed < o.turns / 100 ? 2 : 1)}% of them` : "none of them")),
      "Typical answer": el("span", {}, o.answer_ms.p50 === null ? "-" : duration(o.answer_ms.p50), el("small", {}, "half took less")),
      "Slowest 5%": el("span", {}, o.answer_ms.p95 === null ? "-" : duration(o.answer_ms.p95), el("small", {}, "or longer")),
      "LLM calls": el("span", {}, o.llm_calls.toLocaleString(), el("small", {}, o.model_ms.p50 === null ? "" : `${duration(o.model_ms.p50)} typical`)),
      "Tokens": el("span", {}, compact(tokens(o)), el("small", {}, `${compact(o.input_tokens)} read, ${compact(o.output_tokens)} written`)),
      "Cost": el("span", {}, money(o.cost_usd ?? 0), el("small", {}, o.turns ? `${money((o.cost_usd ?? 0) / o.turns)} a question` : "")),
    }));

    const chart = columnChart({
      title: `Questions per ${o.step_minutes < 60 ? `${o.step_minutes} minute${o.step_minutes > 1 ? "s" : ""}` : o.step_minutes === 60 ? "hour" : "day"}`,
      series: [{ key: "answered", name: "Answered", color: "var(--series-1)" }, { key: "failed", name: "Failed", color: "var(--wrong)" }],
      format: (v) => compact(v), label: o.step_minutes >= 1440 ? (t) => new Date(t).toLocaleDateString(undefined, { day: "numeric", month: "short" }) : dayTime,
    });
    page.append(chart.node);
    chart.update(fillSteps(o.series, o.step_minutes, dashboardHours));

    page.append(el("div", { class: "counts" },
      countList("Devices", o.devices, capital),
      countList("Systems", o.systems, known),
      countList("Browsers", o.browsers, known),
      countList("Countries", o.countries, regionName)));

    page.append(el("div", { class: "tables" },
      table("Models", o.models, { "Model": (g) => g.key || "unknown", "Calls": (g) => g.llm_calls.toLocaleString(), "Tokens": (g) => compact(tokens(g)), "Cost": (g) => money(g.cost_usd) }),
      table("Tools", o.tools, { "Tool": (t) => t.name, "Calls": (t) => t.calls.toLocaleString(), "Failed": (t) => t.failed.toLocaleString(), "Mean time": (t) => duration(t.mean_ms) }),
      table("Most active users", o.users, { "User": (g) => g.key || "unknown", "Questions": (g) => g.turns.toLocaleString(), "Cost": (g) => money(g.cost_usd) })));

    page.append(el("div", {}, el("h3", {}, "Latest failures"), o.failures.length
      ? el("table", {}, el("thead", {}, el("tr", {}, el("th", {}, "Question"), el("th", {}, "What went wrong"), el("th", {}, "When"))),
        el("tbody", {}, o.failures.map((f) => el("tr", { class: "pick", tabindex: 0, onclick: () => { location.hash = "traces/" + f.id; },
          onkeydown: (event) => { if (event.key === "Enter") location.hash = "traces/" + f.id; } },
        el("td", {}, asText(f.question) || "(nothing recorded)"), el("td", { class: "wrong", style: "text-align:left" }, f.answer || "failed"), el("td", {}, when(f.time))))))
      : el("p", { class: "quiet" }, "None in this period.")));
  }

  load();
  return {};
}

// fillSteps adds the steps without a question, so that the columns keep time.
function fillSteps(series, minutes, hours) {
  const step = minutes * 60e3;
  const found = new Map(series.map((p) => [new Date(p.key).getTime(), p]));
  const end = Math.floor(Date.now() / step) * step;
  const points = [];
  for (let t = end - Math.ceil((hours * 60) / minutes - 1) * step; t <= end; t += step) {
    const p = found.get(t);
    points.push({ time: t, answered: p ? p.turns - p.failed : 0, failed: p ? p.failed : 0 });
  }
  return points;
}

const compact = (n) => (n >= 1e6 ? `${(n / 1e6).toFixed(n >= 1e7 ? 0 : 1)}M` : n >= 1e4 ? `${(n / 1e3).toFixed(n >= 1e5 ? 0 : 1)}k` : Math.round(n).toLocaleString());
