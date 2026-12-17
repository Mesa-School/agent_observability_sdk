"use strict";

// ---- small helpers ---------------------------------------------------------

const $ = (id) => document.getElementById(id);

// el makes an element. Text is always added as text, never as HTML, so nothing
// that a model or a user wrote can run here.
function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(props)) {
    if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
    else if (name === "style") node.style.cssText = value;
    else if (value !== undefined && value !== false) node.setAttribute(name, value === true && !name.startsWith("aria-") ? "" : value);
  }
  node.append(...children.flat().filter((child) => child !== null && child !== undefined));
  return node;
}

async function api(path, body) {
  let response;
  try {
    response = await fetch("/api/" + path, body && {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
    });
  } catch {
    throw new Error("The chatbot can't be reached. Start it again with make chat, or make sim.");
  }
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    throw Object.assign(new Error(data.message || `The server answered with status ${response.status}.`), { status: response.status });
  }
  return data;
}

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const count = (n, one, many = one + "s") => `${n.toLocaleString()} ${n === 1 ? one : many}`;
const money = (n) => (n === null ? "unknown" : n === 0 ? "$0" : "$" + (n >= 1 ? n.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 }) : n.toFixed(n < 0.01 ? 6 : 4)));
const duration = (ms) => (ms < 1 ? `${Math.round(ms * 1000)} µs` : ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`);
const when = (time) => new Date(time).toLocaleString(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
const tokens = (t) => t.input_tokens + t.output_tokens;

// rich shows the little Markdown that models like to use.
function rich(text) {
  const inline = (line) => line.split(/(\*\*[^*]+\*\*|`[^`]+`)/).map((part) =>
    part.startsWith("**") && part.length > 4 ? el("strong", {}, part.slice(2, -2))
      : part.startsWith("`") && part.length > 2 ? el("code", {}, part.slice(1, -1)) : part);
  const box = el("div", { class: "text" });
  text.split(/```\w*\n?/).forEach((block, i) => {
    if (i % 2) return box.append(el("pre", {}, el("code", {}, block.trimEnd())));
    for (const part of block.split(/\n{2,}/)) {
      const lines = part.split("\n").filter((line) => line.trim());
      if (!lines.length) continue;
      const bullet = /^\s*[-*] +/, numbered = /^\s*\d+[.)] +/;
      const list = [[bullet, "ul"], [numbered, "ol"]].find(([mark]) => lines.every((line) => mark.test(line)));
      if (list) box.append(el(list[1], {}, lines.map((line) => el("li", {}, inline(line.replace(list[0], ""))))));
      else if (lines.length === 1 && /^#+ /.test(lines[0])) box.append(el("h3", {}, inline(lines[0].replace(/^#+ /, ""))));
      else box.append(el("p", {}, inline(lines.join("\n"))));
    }
  });
  return box;
}

// choice shows buttons of which one is pressed.
const choice = (label, options, current, pick) => el("div", { class: "choice", role: "group", "aria-label": label },
  Object.entries(options).map(([key, text]) => el("button", { type: "button", "aria-pressed": String(key === String(current)), onclick: () => pick(key) }, text)));

const numbers = (values) => el("dl", { class: "numbers" },
  Object.entries(values).map(([name, value]) => el("div", {}, el("dt", {}, name), el("dd", {}, value instanceof Node ? value : String(value)))));

// bar places a step on a timeline that lasts total milliseconds.
const bar = (step, total) => el("span", { class: `bar ${step.type}`,
  style: `left:${(100 * step.offset_ms) / total}%;width:${(100 * step.milliseconds) / total}%` });

// ---- this device --------------------------------------------------------------

// client is what only the browser can tell about the device. The server already
// knows the rest from the request. Nothing here needs the user's permission.
const client = (async () => {
  const hints = await navigator.userAgentData?.getHighEntropyValues(["model", "platformVersion", "architecture"]).catch(() => null);
  const version = Number.parseInt(hints?.platformVersion); // Windows 11 calls itself 13 or higher
  const os = hints && (hints.platform === "Windows" ? "Windows " + (version >= 13 ? 11 : 10) : `${hints.platform} ${hints.platformVersion}`.trim());
  const known = {
    os, model: hints?.model, architecture: hints?.architecture,
    timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    screen: { width: screen.width, height: screen.height, pixel_ratio: devicePixelRatio, orientation: screen.orientation?.type },
    window: { width: innerWidth, height: innerHeight },
    touch: navigator.maxTouchPoints > 0,
    color_scheme: matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light",
    cpu_cores: navigator.hardwareConcurrency, memory_gb: navigator.deviceMemory,
    connection: navigator.connection?.effectiveType,
  };
  return Object.fromEntries(Object.entries(known).filter(([, value]) => value !== undefined && value !== null && value !== ""));
})();

// ---- state -------------------------------------------------------------------

const newSession = () => "chat-" + [...crypto.getRandomValues(new Uint8Array(4))].map((b) => b.toString(16).padStart(2, "0")).join("");

// A reload keeps the chat, and closing the tab forgets it.
const state = Object.assign({ user: "demo-user", session: newSession(), messages: [] }, JSON.parse(sessionStorage.getItem("chat") || "{}"));
const save = () => sessionStorage.setItem("chat", JSON.stringify(state));
let busy = false;

// ---- chat ----------------------------------------------------------------------

const EXAMPLES = ["What is 18% of 2,450?", "What time is it in Tokyo?", "Does tracing slow my app down?"];

function chatPage(view) {
  const lines = el("div", { class: "lines", "aria-live": "polite" });
  const input = el("input", { "aria-label": "Your message", placeholder: "Ask something", autocomplete: "off" });
  const send = el("button", { class: "send" }, "Send");
  const form = el("form", { onsubmit: (event) => { event.preventDefault(); ask(input.value); } }, el("div", {}, input, send));

  const draw = () => {
    send.disabled = busy;
    lines.replaceChildren(...state.messages.map(line));
    if (!state.messages.length) {
      lines.append(el("div", { class: "welcome" }, el("h2", {}, "Ask the agent something"),
        el("p", {}, "It can use a calculator, a clock and a small docs search. Under each answer you see what it did, and you can open its trace."),
        el("div", {}, EXAMPLES.map((text) => el("button", { class: "plain", type: "button", onclick: () => ask(text) }, text)))));
    }
    if (busy) lines.append(el("div", { class: "line thinking" }, el("p", { class: "quiet" }, "Working on it"), el("span", { class: "track" }, el("span", { class: "bar" }))));
    lines.scrollTop = lines.scrollHeight;
  };

  async function ask(text) {
    text = text.trim();
    if (!text || busy) return;
    const session = state.session;
    const question = { role: "user", content: text };
    state.messages.push(question);
    busy = true;
    input.value = "";
    draw();
    let reply;
    try {
      // A question that failed isn't part of the conversation.
      const messages = state.messages.filter((m) => !m.failed && !m.error).map(({ role, content }) => ({ role, content }));
      const { answer, trace_id } = await api("chat", { messages, user_id: state.user || "anonymous", session_id: session, client: await client });
      reply = { role: "assistant", content: answer, trace: trace_id };
    } catch (error) {
      question.failed = true;
      reply = { role: "assistant", error: error.message };
    }
    busy = false;
    if (state.session !== session) return current.redraw?.(); // a new chat was started meanwhile
    state.messages.push(reply);
    save();
    current.redraw?.();
    if (reply.trace) follow(reply);
  }

  view.append(el("div", { class: "chat" }, lines, form));
  draw();
  input.focus();
  state.messages.filter((m) => m.trace && !m.strip).forEach(follow); // the page was reloaded while waiting
  return { redraw: draw };
}

async function follow(reply) {
  reply.strip = await waitForTrace(reply.trace);
  save();
  current.redraw?.();
}

function line(message) {
  if (message.role === "user") return el("div", { class: "line mine" }, el("div", {}, message.content));
  if (message.error) {
    return el("div", { class: "line" }, el("p", { class: "wrong" }, "The agent couldn't answer: " + message.error),
      el("p", { class: "quiet" }, "If it got as far as calling the model, the failed turn is on the Traces page."));
  }
  return el("div", { class: "line" }, rich(message.content || "(The model sent an empty answer.)"), strip(message));
}

function strip({ trace, strip }) {
  if (!strip) return el("p", { class: "quiet" }, "Saving the trace in MongoDB");
  if (strip.missing) return el("p", { class: "quiet" }, strip.missing);
  return el("button", { class: "strip", type: "button", title: "Open the trace", onclick: () => { location.hash = "traces/" + trace; } },
    el("span", { class: "track" }, strip.steps.map((step) => bar(step, strip.total))), el("span", { class: "facts" }, strip.facts));
}

// waitForTrace waits until the trace has arrived in MongoDB, which takes up to a
// second because the SDK writes in the background.
async function waitForTrace(id) {
  for (let i = 0; i < 25; i++) {
    try {
      const { trace, steps } = await api("traces/" + id);
      if (!trace) {
        await sleep(400);
        continue;
      }
      const used = [...new Set(steps.filter((s) => s.type === "tool").map((s) => s.name))];
      return {
        total: Math.max(trace.milliseconds, 1),
        steps: steps.slice(1).map(({ type, offset_ms, milliseconds }) => ({ type, offset_ms, milliseconds })),
        facts: [count(trace.llm_calls, "LLM call"), used.join(", ") || "no tools", count(tokens(trace), "token"), money(trace.cost_usd), duration(trace.milliseconds)].join(", "),
      };
    } catch (error) {
      return { missing: error.message };
    }
  }
  return { missing: "The trace hasn't arrived in MongoDB." };
}

// ---- traces ----------------------------------------------------------------------

const SCOPES = { session: "This chat", user: "This user", everyone: "Everyone" };
let scope = "session";

function tracesPage(view, selected) {
  const body = el("div", {});
  const head = el("div", { class: "bar-top" });
  view.append(el("div", { class: "page" }, head, body));
  let latest = 0; // a slow answer must not replace a newer one

  async function load() {
    const mine = ++latest;
    head.replaceChildren(el("h2", {}, "Traces"),
      choice("Whose turns to show", SCOPES, scope, (key) => { scope = key; selected = undefined; load(); }),
      el("button", { class: "plain", type: "button", onclick: load }, "Refresh"));
    const filter = { session: { session_id: state.session }, user: { user_id: state.user }, everyone: {} }[scope];
    try {
      const { traces, waiting } = await api("traces?" + new URLSearchParams(filter));
      if (mine !== latest) return;
      if (selected && scope !== "everyone" && !traces.some((t) => t.id === selected)) {
        scope = "everyone"; // a link to a turn of someone else
        return load();
      }
      if (!traces.length) {
        body.replaceChildren(el("p", {}, waiting ? "Your steps are on their way to MongoDB. Press Refresh." : "No turns yet. Ask the agent something on the Chat page, or choose Everyone."));
        return;
      }
      const id = traces.some((t) => t.id === selected) ? selected : traces[0].id;
      const detail = el("div", { class: "detail" });
      body.replaceChildren(el("div", { class: "split" }, el("div", { class: "turns" }, traces.map((t) =>
        el("button", { type: "button", "aria-current": t.id === id, onclick: () => { selected = t.id; history.replaceState(null, "", "#traces/" + t.id); load(); } },
          el("b", {}, asText(t.question) || "(nothing recorded)"),
          el("span", { class: "quiet" }, when(t.time), ", ", money(t.cost_usd)), t.failed ? el("span", { class: "wrong quiet" }, ", failed") : null))), detail));
      const { trace, steps } = await api("traces/" + id);
      if (mine === latest) detail.append(...turn(trace, steps));
    } catch (error) {
      if (mine === latest) body.replaceChildren(el("p", { class: "wrong" }, error.message));
    }
  }
  load();
  return {};
}

// pretty writes a value as JSON, with the names in alphabetical order.
const pretty = (value) => JSON.stringify(value, (_, v) => (v && typeof v === "object" && !Array.isArray(v)
  ? Object.fromEntries(Object.entries(v).sort(([a], [b]) => a.localeCompare(b))) : v), 2);

const asText = (value) => (value === null || value === undefined ? "" : typeof value === "string" ? value : typeof value.content === "string" ? value.content : pretty(value));

function turn(trace, steps) {
  const total = Math.max(trace.milliseconds, 1);
  return [
    el("div", {}, el("h2", {}, asText(trace.question)),
      el("p", { class: "quiet" }, `Asked by ${trace.user_id || "nobody known"} in ${trace.session_id || "no chat"}, ${when(trace.time)}. Trace `, el("code", {}, trace.id)),
      trace.from ? el("p", { class: "quiet" }, "From ", trace.from) : null),
    numbers({ "Time": duration(trace.milliseconds), "LLM calls": trace.llm_calls, "Tool calls": trace.tool_calls, "Tokens": tokens(trace).toLocaleString(), "Cost": money(trace.cost_usd) }),
    el("div", { class: "legend quiet" }, ["agent", "llm", "tool"].map((type) => el("span", { style: `--c:var(--${type})` }, { agent: "Agent", llm: "LLM call", tool: "Tool" }[type]))),
    el("div", { class: "steps" }, steps.map((step) => el("details", {},
      el("summary", {}, el("span", { class: "name" + (step.status === "error" ? " wrong" : ""), style: `padding-left:${step.depth * 16}px`, title: step.name }, step.name),
        el("span", { class: "track" }, bar(step, total)), el("span", { class: "time quiet" }, duration(step.milliseconds))),
      inside(step)))),
    el("p", { class: "quiet" }, "Open a step to see what went in and what came out."),
  ];
}

function inside(step) {
  const facts = step.type !== "llm" ? {} : {
    "Read": count(step.input_tokens, "token"), "From cache": count(step.cached_tokens, "token"), "Wrote": count(step.output_tokens, "token"),
    "Reasoning": count(step.reasoning_tokens, "token"), "Cost": money(step.cost_usd),
  };
  const source = { reported: "as reported by the provider", computed: "worked out from the price table", unpriced: "unknown, because this model has no price", no_usage: "unknown, because the provider sent no token counts" }[step.cost_source];
  const section = (title, value) => (value === null || value === undefined || value === "" || (typeof value === "object" && !Object.keys(value).length) ? null
    : el("div", {}, el("h3", {}, title), el("pre", {}, typeof value === "string" ? value : pretty(value))));
  return el("div", { class: "inside" },
    step.error ? el("p", { class: "wrong" }, step.error) : null,
    step.model ? el("p", { class: "quiet" }, `${step.model} from ${step.provider}. Cost ${source}.`) : null,
    step.type === "llm" ? numbers(facts) : null,
    section("Input", step.input), section("Output", step.output), section("Metadata", step.metadata), section("Attributes", step.attributes), section("Token counts as sent by the provider", step.usage_raw));
}

// ---- costs -----------------------------------------------------------------------

const PERIODS = { 1: "Last hour", 24: "24 hours", 168: "7 days", 720: "30 days" };
let period = 24;

function costsPage(view) {
  const body = el("div", { class: "page" });
  view.append(body);
  async function load() {
    const head = el("div", { class: "bar-top" }, el("h2", {}, "Costs"),
      choice("Period", PERIODS, period, (key) => { period = Number(key); load(); }), el("button", { class: "plain", type: "button", onclick: load }, "Refresh"));
    try {
      const asked = period;
      const costs = await api("costs?" + new URLSearchParams({ hours: period }));
      if (asked !== period) return;
      body.replaceChildren(head, numbers({
        "Spent": money(costs.cost_usd ?? 0), "Turns": costs.turns, "LLM calls": costs.llm_calls, "Tool calls": costs.tool_calls,
        "Tokens read": costs.input_tokens.toLocaleString(), "Tokens written": costs.output_tokens.toLocaleString(), "Failed steps": costs.errors,
        "Typical LLM call": costs.p50_ms === null ? "none" : duration(costs.p50_ms), "Slowest 5% take over": costs.p95_ms === null ? "none" : duration(costs.p95_ms),
      }));
      if (!costs.turns) return body.append(el("p", {}, "Nothing in this period. Ask the agent something on the Chat page."));
      body.append(columns(costs), el("div", { class: "tables" },
        table("By model", costs.models, { "Model": (g) => g.key || "unknown", "LLM calls": (g) => g.llm_calls, "Tokens": (g) => tokens(g).toLocaleString(), "Cost": (g) => money(g.cost_usd) }),
        table("By user", costs.users, { "User": (g) => g.key || "unknown", "Turns": (g) => g.turns, "Tool calls": (g) => g.tool_calls, "Cost": (g) => money(g.cost_usd) })));
    } catch (error) {
      body.replaceChildren(head, el("p", { class: "wrong" }, error.message));
    }
  }
  load();
  return {};
}

// columns draws one column for each hour or day, also for those without a call.
function columns({ quarters }) {
  const unit = period > 24 ? "day" : "hour";
  const begin = (t) => (unit === "hour" ? t.setMinutes(0, 0, 0) : t.setHours(0, 0, 0, 0));
  const spent = new Map();
  for (const q of quarters) {
    const at = begin(new Date(q.key));
    const sum = spent.get(at) ?? { cost_usd: 0, llm_calls: 0 };
    spent.set(at, { cost_usd: sum.cost_usd + q.cost_usd, llm_calls: sum.llm_calls + q.llm_calls });
  }
  const times = [];
  for (const t = new Date(), start = Date.now() - period * 3600e3; ;) {
    begin(t);
    times.unshift(new Date(t));
    if (t.getTime() <= start) break;
    unit === "hour" ? t.setTime(t.getTime() - 3600e3) : t.setDate(t.getDate() - 1);
  }
  const most = Math.max(...[...spent.values()].map((p) => p.cost_usd), 1e-9);
  const name = (t) => (unit === "hour" ? when(t) : t.toLocaleDateString(undefined, { day: "numeric", month: "short" }));
  return el("figure", { style: "margin:0" }, el("h3", {}, `Spent per ${unit}`), el("p", { class: "quiet" }, `The highest column is ${money(most)}.`),
    el("div", { class: "columns", role: "img", "aria-label": `Spending per ${unit}, at most ${money(most)}` }, times.map((t) => {
      const p = spent.get(t.getTime());
      return el("div", { title: `${name(t)}: ${p ? `${money(p.cost_usd)}, ${count(p.llm_calls, "LLM call")}` : "nothing"}` }, el("i", { style: `height:${p ? Math.max((100 * p.cost_usd) / most, 1) : 0}%` }));
    })), el("div", { class: "axis quiet" }, el("span", {}, name(times[0])), el("span", {}, name(times.at(-1)))));
}

const table = (title, rows, cells) => el("div", {}, el("h3", {}, title), el("table", {},
  el("thead", {}, el("tr", {}, Object.keys(cells).map((name) => el("th", {}, name)))),
  el("tbody", {}, (rows ?? []).map((row) => el("tr", {}, Object.values(cells).map((cell) => el("td", {}, String(cell(row)))))))));

// ---- start -------------------------------------------------------------------------

let current = {};

const PAGES = { dashboard: dashboardPage, chat: chatPage, traces: tracesPage, costs: costsPage, load: loadPage };

function open() {
  let [name, id] = location.hash.slice(1).split("/");
  if (!PAGES[name]) name = "dashboard";
  for (const link of document.querySelectorAll("nav a")) {
    if (link.hash === "#" + name) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  current.stop?.(); // a page that refreshes itself stops
  $("view").replaceChildren();
  current = PAGES[name]($("view"), id);
}

$("user").value = state.user;
$("user").addEventListener("input", (event) => { state.user = event.target.value.trim(); save(); });
$("new-chat").addEventListener("click", () => {
  Object.assign(state, { session: newSession(), messages: [] });
  save();
  location.hash === "#chat" ? open() : (location.hash = "chat");
});
window.addEventListener("hashchange", open);
api("about").then(({ model, live, stored_in, server }) => $("about").replaceChildren(
  el("p", {}, !live ? "A stand-in answers, because OPENROUTER_API_KEY isn't set in .env."
    : model.startsWith("simulated") ? `A simulated model answers (${model}), so that load tests cost nothing.` : `${model} answers, through OpenRouter.`),
  el("p", {}, `Traces go to ${stored_in} in MongoDB, on ${server}.`)), (error) => $("about").replaceChildren(error.message));
open();
