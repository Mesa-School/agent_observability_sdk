// Prints the last 20 spans, newest first. Run it with make logs.
const tokens = (s) =>
  [
    "input_tokens",
    "cache_read_tokens",
    "cache_write_tokens",
    "output_tokens",
  ].reduce((sum, field) => sum + Number(s[field] ?? 0), 0);

const spans = db.llm_spans
  .find()
  .sort({ start_time: -1, _id: -1 })
  .limit(20)
  .toArray();

if (spans.length === 0) {
  print("No spans yet. Run make demo first.");
} else {
  console.table(
    spans.map((s) => ({
      "started (UTC)": s.start_time
        .toISOString()
        .slice(0, 19)
        .replace("T", " "),
      project: s.project_id,
      step: s.name,
      type: s.type,
      ms: s.end_time - s.start_time,
      tokens: tokens(s) || "",
      cost: s.cost_usd ? `$${s.cost_usd}` : "",
      status: s.status,
    })),
  );
}
