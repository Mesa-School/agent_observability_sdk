package traces

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// An Overview is what the Dashboard shows about a period: how many questions
// were answered, how fast, for whom, on what, and at what cost.
type Overview struct {
	Totals
	// Answer is how long the answers took, in milliseconds, and Model how long
	// the calls to the model did.
	Answer Percentiles `json:"answer_ms"`
	Model  Percentiles `json:"model_ms"`
	// Step is the length of each point of Series, in minutes.
	Step   int     `json:"step_minutes"`
	Series []Count `json:"series"`
	// Who asked, and from where: by kind of device, operating system,
	// browser and country.
	Devices   []Count `json:"devices"`
	Systems   []Count `json:"systems"`
	Browsers  []Count `json:"browsers"`
	Countries []Count `json:"countries"`
	Models    []Group `json:"models"`
	Tools     []Tool  `json:"tools"`
	Users     []Group `json:"users"`
	Failures  []Trace `json:"failures"`
}

// Percentiles are the 50th, 95th and 99th.
type Percentiles struct {
	P50 *float64 `json:"p50"`
	P95 *float64 `json:"p95"`
	P99 *float64 `json:"p99"`
}

// A Count is how many questions one key had, and how many of them failed.
type Count struct {
	Key    any   `bson:"_id" json:"key"`
	Turns  int64 `bson:"turns" json:"turns"`
	Failed int64 `bson:"failed" json:"failed"`
}

// A Tool is how often a tool was used, and how long it took.
type Tool struct {
	Name   string  `bson:"_id" json:"name"`
	Calls  int64   `bson:"calls" json:"calls"`
	Failed int64   `bson:"failed" json:"failed"`
	Mean   float64 `bson:"mean_ms" json:"mean_ms"`
}

// overviewStep picks the length of a chart's point, in minutes, so that a
// period has between about 48 and 300 of them.
func overviewStep(hours int) int {
	switch {
	case hours <= 1:
		return 1
	case hours <= 6:
		return 5
	case hours <= 24:
		return 15
	case hours <= 24*7:
		return 60
	default:
		return 24 * 60
	}
}

// Overview adds up the last hours.
func (r *Reader) Overview(ctx context.Context, hours int) (*Overview, error) {
	spans, err := r.spans()
	if err != nil {
		return nil, err
	}
	step := overviewStep(hours)
	roots := bson.D{{Key: "$match", Value: bson.M{"parent_span_id": bson.M{"$exists": false}}}}
	failed := bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"$status", "error"}}, 1, 0}}}
	countBy := func(key any, limit int) bson.A {
		return bson.A{roots,
			bson.D{{Key: "$group", Value: bson.M{"_id": key, "turns": bson.M{"$sum": 1}, "failed": failed}}},
			bson.D{{Key: "$sort", Value: bson.D{{Key: "turns", Value: -1}, {Key: "_id", Value: 1}}}},
			bson.D{{Key: "$limit", Value: limit}}}
	}
	text := func(fields ...string) bson.M { // the first field that is set, or "unknown"
		values := bson.A{}
		for _, f := range fields {
			values = append(values, "$metadata."+f)
		}
		return bson.M{"$ifNull": append(values, "unknown")}
	}
	duration := bson.M{"$ifNull": bson.A{"$duration_ms", bson.M{"$subtract": bson.A{"$end_time", "$start_time"}}}}
	percentiles := func(match bson.D) bson.A {
		return bson.A{match, bson.D{{Key: "$group", Value: bson.M{"_id": nil, "p": bson.M{"$percentile": bson.M{
			"input": duration, "p": bson.A{0.5, 0.95, 0.99}, "method": "approximate"}}}}}}
	}
	llm := bson.D{{Key: "$match", Value: bson.M{"type": "llm"}}}
	dearestFirst := bson.D{{Key: "$sort", Value: bson.D{{Key: "cost_usd", Value: -1}, {Key: "_id", Value: 1}}}}

	var result []struct {
		All       []Totals
		Answer    []struct{ P []*float64 }
		Model     []struct{ P []*float64 }
		Series    []Count
		Devices   []Count
		Systems   []Count
		Browsers  []Count
		Countries []Count
		Models    []Group
		Tools     []Tool
		Users     []Group
		Failures  []span
	}
	// One pass over the period, on one thread of MongoDB. It reads every span of
	// the period, which takes about 10 seconds for a million of them: past that,
	// a dashboard needs totals that are kept per minute as spans arrive.
	cursor, err := spans.Aggregate(ctx, bson.A{
		bson.D{{Key: "$match", Value: bson.M{"project_id": r.Project, "start_time": bson.M{"$gte": time.Now().Add(-time.Duration(hours) * time.Hour)}}}},
		bson.D{{Key: "$facet", Value: bson.M{
			"all":    bson.A{totals(nil)},
			"answer": percentiles(roots),
			"model":  percentiles(llm),
			"series": bson.A{roots,
				bson.D{{Key: "$group", Value: bson.M{"_id": bson.M{"$dateTrunc": bson.M{"date": "$start_time", "unit": "minute", "binSize": step}},
					"turns": bson.M{"$sum": 1}, "failed": failed}}},
				bson.D{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}}},
			"devices":   countBy(text("device.type"), 8),
			"systems":   countBy(text("client.os", "device.os"), 8),
			"browsers":  countBy(text("device.browser"), 8),
			"countries": countBy(text("network.country"), 12),
			"models":    bson.A{llm, totals("$model"), dearestFirst, bson.D{{Key: "$limit", Value: 8}}},
			"tools": bson.A{bson.D{{Key: "$match", Value: bson.M{"type": "tool"}}},
				bson.D{{Key: "$group", Value: bson.M{"_id": "$name", "calls": bson.M{"$sum": 1}, "failed": failed, "mean_ms": bson.M{"$avg": duration}}}},
				bson.D{{Key: "$sort", Value: bson.D{{Key: "calls", Value: -1}, {Key: "_id", Value: 1}}}}, bson.D{{Key: "$limit", Value: 8}}},
			"users": bson.A{totals("$user_id"), bson.D{{Key: "$sort", Value: bson.D{{Key: "turns", Value: -1}, {Key: "_id", Value: 1}}}},
				bson.D{{Key: "$limit", Value: 8}}},
			"failures": bson.A{bson.D{{Key: "$match", Value: bson.M{"parent_span_id": bson.M{"$exists": false}, "status": "error"}}},
				bson.D{{Key: "$sort", Value: bson.D{{Key: "start_time", Value: -1}}}}, bson.D{{Key: "$limit", Value: 8}}},
		}}},
	}, options.Aggregate().SetAllowDiskUse(true))
	if err := all(ctx, cursor, err, &result); err != nil {
		return nil, err
	}
	found := result[0] // $facet always returns one document
	o := &Overview{Step: step, Series: found.Series, Devices: found.Devices, Systems: found.Systems, Browsers: found.Browsers,
		Countries: found.Countries, Models: found.Models, Tools: found.Tools, Users: found.Users, Failures: []Trace{}}
	if len(found.All) > 0 {
		o.Totals = found.All[0]
	}
	for into, from := range map[*Percentiles][]struct{ P []*float64 }{&o.Answer: found.Answer, &o.Model: found.Model} {
		if len(from) > 0 && len(from[0].P) == 3 {
			*into = Percentiles{from[0].P[0], from[0].P[1], from[0].P[2]}
		}
	}
	for _, s := range found.Failures {
		o.Failures = append(o.Failures, Trace{ID: s.TraceID, Time: s.Start, UserID: s.UserID, SessionID: s.SessionID, From: s.Metadata.from(),
			Question: s.Asked, Answer: s.Error, Failed: true, Milliseconds: s.milliseconds()})
	}
	return o, nil
}
