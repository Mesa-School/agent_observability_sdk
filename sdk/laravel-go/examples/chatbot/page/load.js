"use strict";

// The Load test page: what the chatbot's servers did over the last minutes, or
// during one run of the load generator, and the runs so far. Every server
// saves a sample every five seconds, so the page asks again as often.

const LIVE_WINDOWS = { 15: "15 minutes", 60: "Hour", 360: "6 hours" };
let liveMinutes = 15;

const perMinute = (v) => compact(v);
const percent = (v) => `${Math.round(v)}%`;
const megabytes = (v) => (v >= 1024 ? `${(v / 1024).toFixed(1)} GB` : `${Math.round(v)} MB`);
const RUN_STATUS = { running: ["Running", "var(--series-2)"], finished: ["Finished", "var(--series-1)"], stopped: ["Stopped", "var(--planned)"], lost: ["Lost", "var(--wrong)"] };

function loadPage(view, runID) {
  const page = el("div", { class: "page" });
  view.append(page);
  let timer = 0, stopped = false, latest = 0;

  const charts = {
    questions: lineChart({ title: "Questions a minute",
      note: "Planned is what the load generator meant to send, Sent what it did, Answered what came back with status 200.",
      series: [{ key: "planned", name: "Planned", color: "var(--planned)", dashed: true }, { key: "sent", name: "Sent", color: "var(--series-2)" },
        { key: "answered", name: "Answered", color: "var(--series-1)" }],
      format: perMinute, empty: "No questions yet." }),
    times: lineChart({ title: "Answer time on the server",
      note: "Half the chats took less than p50, and all but 1 in 100 less than p99. The simulated model alone takes about 1.9 s.",
      series: [{ key: "p50_ms", name: "p50", color: "var(--p50)" }, { key: "p95_ms", name: "p95", color: "var(--p95)" }, { key: "p99_ms", name: "p99", color: "var(--p99)" }],
      format: (v) => duration(v), empty: "No chats yet." }),
    cpu: lineChart({ title: "CPU", note: "The busiest app server, and its whole machine, which may run MongoDB too.",
      series: [{ key: "cpu", name: "App", color: "var(--series-1)" }, { key: "host_cpu", name: "Machine", color: "var(--series-2)" }],
      format: percent, ceiling: 100, empty: "No CPU readings. They come from Linux servers only." }),
    spans: lineChart({ title: "Spans written to MongoDB a second", series: [{ key: "spans_per_second", name: "Written", color: "var(--series-1)" }],
      format: (v) => compact(v), empty: "No spans yet." }),
    waiting: lineChart({ title: "Questions in progress",
      note: "On the servers, and those the load generator still waits for. When they keep rising, the chatbot can't keep up.",
      series: [{ key: "in_flight", name: "Servers", color: "var(--series-1)" }, { key: "client_in_flight", name: "Generator", color: "var(--series-2)" }],
      format: (v) => compact(v) }),
    memory: lineChart({ title: "Memory of the app", series: [{ key: "memory_mb", name: "Memory", color: "var(--series-1)" }], format: megabytes }),
  };
  const lead = el("div", { class: "lead" });
  const facts = el("div", {});
  const hosts = el("div", {});
  const runs = el("div", {});
  const problem = el("p", { class: "wrong", hidden: true });
  const head = el("div", { class: "bar-top" });
  page.append(head, problem, lead, facts, el("div", { class: "charts" }, Object.values(charts).map((c) => c.node)), hosts, runs, howTo());

  async function load() {
    clearTimeout(timer);
    const mine = ++latest;
    head.replaceChildren(el("h2", {}, runID ? "Load test" : "Load test, live"),
      runID ? el("a", { href: "#load" }, "Back to live") : choice("Window", LIVE_WINDOWS, liveMinutes, (key) => { liveMinutes = Number(key); load(); }),
      el("button", { class: "plain", type: "button", onclick: load }, "Refresh"));
    let data, list;
    try {
      [data, list] = await Promise.all([api("load?" + new URLSearchParams(runID ? { run: runID } : { minutes: liveMinutes })), api("load/runs")]);
      problem.hidden = true;
    } catch (error) {
      if (mine !== latest || stopped) return;
      problem.textContent = error.message;
      problem.hidden = false;
      timer = setTimeout(load, 10e3);
      return;
    }
    if (mine !== latest || stopped) return;
    for (const c of Object.values(charts)) c.update(data.points.map((p) => ({ ...p })));
    drawLead(data);
    drawHosts(data.hosts);
    drawRuns(list.runs, data.run);
    // Keep watching while something can change.
    if (!runID || data.run?.status === "running") timer = setTimeout(load, document.hidden ? 15e3 : 5e3);
  }

  function drawLead(data) {
    const run = data.run;
    const recent = data.points.filter((p) => p.chats !== null).slice(-7, -1); // the last minute, without the step still filling
    const answered = recent.length ? recent.reduce((sum, p) => sum + p.chats, 0) / recent.length : 0;
    const finished = runID && run?.summary;
    const figure = finished ? run.summary.best_minute : answered;
    let story;
    if (finished) {
      story = `answers in the best minute of ${run.name}, which ${RUN_STATUS[run.status]?.[0].toLowerCase() ?? run.status} after ${clockSpan(new Date(run.ended) - new Date(run.started))}.`;
    } else if (run && run.status === "running") {
      story = `questions answered a minute, over the last minute. The test ${run.name} is running for ${clockSpan(Date.now() - new Date(run.started))}, from ${run.from}, up to ${compact(run.peak_rate)} a second.`;
    } else {
      story = "questions answered a minute, over the last minute, by all the app servers together.";
    }
    lead.replaceChildren(el("span", { class: "figure" }, Math.round(figure).toLocaleString()), el("p", {}, story));

    const last = data.points.findLast((p) => p.chats !== null);
    const summary = runID ? run?.summary : null;
    const dropped = data.points.reduce((sum, p) => sum + p.spans_dropped, 0);
    facts.replaceChildren(numbers(summary ? {
      "Sent": summary.sent.toLocaleString(),
      "Answered": summary.answered.toLocaleString(),
      "Failed": el("span", {}, summary.failed.toLocaleString(), el("small", {}, failureReasons(summary))),
      "Typical answer": summary.p50_ms === null ? "-" : duration(summary.p50_ms),
      "Slowest 5%": summary.p95_ms === null ? "-" : duration(summary.p95_ms),
      "Slowest 1%": summary.p99_ms === null ? "-" : duration(summary.p99_ms),
      "Peak app CPU": summary.peak_cpu === null || summary.peak_cpu === undefined ? "-" : percent(summary.peak_cpu),
      "Spans written": el("span", {}, compact(summary.spans_written), el("small", {}, `${summary.spans_dropped.toLocaleString()} dropped`)),
    } : {
      "Answer time p50": last?.p50_ms == null ? "-" : duration(last.p50_ms),
      "p95": last?.p95_ms == null ? "-" : duration(last.p95_ms),
      "p99": last?.p99_ms == null ? "-" : duration(last.p99_ms),
      "Failed a minute": last?.chats_failed == null ? "-" : compact(last.chats_failed),
      "App CPU": last?.cpu == null ? "-" : percent(last.cpu),
      "Memory": last?.memory_mb == null ? "-" : megabytes(last.memory_mb),
      "Spans a second": last?.spans_per_second == null ? "-" : compact(last.spans_per_second),
      "Spans dropped": el("span", { class: dropped ? "wrong" : undefined }, dropped.toLocaleString(), el("small", {}, "in this window")),
    }));
  }

  function drawHosts(list) {
    hosts.replaceChildren(el("h3", {}, "App servers now"), list.length ? el("table", {},
      el("thead", {}, el("tr", {}, ["Server", "Cores", "CPU", "Machine", "Memory", "Goroutines", "In progress", "Spans waiting"].map((t) => el("th", {}, t)))),
      el("tbody", {}, list.map((h) => el("tr", {}, el("td", {}, `${h.host} (${h.pid})`), el("td", {}, h.cores),
        el("td", {}, h.cpu == null ? "-" : percent(h.cpu)), el("td", {}, h.host_cpu == null ? "-" : percent(h.host_cpu)),
        el("td", {}, megabytes(h.memory_mb)), el("td", {}, h.goroutines.toLocaleString()), el("td", {}, h.in_flight.toLocaleString()),
        el("td", {}, h.spans.pending.toLocaleString()))))) : el("p", { class: "quiet" }, "No server sent a sample in the last half minute. Is the chatbot running?"));
  }

  function drawRuns(list, current) {
    if (!list.length) return runs.replaceChildren(el("h3", {}, "Runs"), el("p", { class: "quiet" }, "No load test yet. Start one with the commands below."));
    runs.replaceChildren(el("h3", {}, "Runs"), el("p", { class: "quiet" }, "Open a run to see its charts."), el("table", {},
      el("thead", {}, el("tr", {}, ["Run", "Started", "Status", "Peak rate", "Sent", "Best minute", "p95", "Failed", "Peak CPU", "Spans dropped"].map((t) => el("th", {}, t)))),
      el("tbody", {}, list.map((r) => {
        const s = r.summary;
        const [status, color] = RUN_STATUS[r.status] ?? [r.status, "var(--muted)"];
        const go = () => { location.hash = "load/" + r.id; };
        return el("tr", { class: "pick", tabindex: 0, "aria-current": r.id === runID || r.id === current?.id ? "true" : undefined, onclick: go,
          onkeydown: (event) => { if (event.key === "Enter") go(); } },
        el("td", {}, r.name), el("td", {}, when(r.started)), el("td", {}, el("span", { class: "status", style: `--c:${color}` }, status)),
        el("td", {}, `${compact(r.peak_rate)}/s`), el("td", {}, s ? compact(s.sent) : "-"), el("td", {}, s ? compact(s.best_minute) : "-"),
        el("td", {}, s?.p95_ms == null ? "-" : duration(s.p95_ms)), el("td", { class: s?.failed ? "wrong" : undefined }, s ? s.failed.toLocaleString() : "-"),
        el("td", {}, s?.peak_cpu == null ? "-" : percent(s.peak_cpu)), el("td", { class: s?.spans_dropped ? "wrong" : undefined }, s ? s.spans_dropped.toLocaleString() : "-"));
      }))));
  }

  const visible = () => { if (!document.hidden && !stopped) load(); };
  document.addEventListener("visibilitychange", visible);
  load();
  return {
    stop() {
      stopped = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", visible);
    },
  };
}

function failureReasons(summary) {
  const reasons = Object.entries(summary.failures ?? {}).sort(([, a], [, b]) => b - a);
  return reasons.length ? reasons.map(([reason, n]) => `${n.toLocaleString()} ${/^\d+$/.test(reason) ? "status " + reason : reason}`).join(", ") : "none";
}

const clockSpan = (ms) => {
  const seconds = Math.max(0, Math.round(ms / 1000));
  const h = Math.floor(seconds / 3600), m = Math.floor((seconds % 3600) / 60), s = seconds % 60;
  return h ? `${h} h ${m} min` : m ? `${m} min ${s} s` : `${s} s`;
};

function howTo() {
  return el("div", { class: "how" }, el("h3", {}, "Run a load test"),
    el("p", {}, "On your machine, start the chatbot with a simulated model and a local MongoDB, so that a million questions cost nothing. In another terminal, from the SDK's folder:"),
    el("pre", {}, el("code", {}, "make sim\nmake load PLAN=1m:100,5m:1000,2m:1000")),
    el("p", {}, "Each stage of the plan moves to a rate of questions a second over a time: 1m:100 rises to 100 a second over a minute. On AWS, the test environment in infra/aws-loadtest runs the same programs on machines of their own."));
}
