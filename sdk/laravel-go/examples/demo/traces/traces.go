// Package traces reads traces back from MongoDB, the way a page of your own
// could.
package traces

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// A Reader reads from the collection that llmtrace writes to.
type Reader struct{ URL, Database, Collection string }

type span struct {
	ID         string          `bson:"_id"`
	Parent     string          `bson:"parent_span_id"`
	Name       string          `bson:"name"`
	Type       string          `bson:"type"`
	Status     string          `bson:"status"`
	Start      time.Time       `bson:"start_time"`
	End        time.Time       `bson:"end_time"`
	Input      int64           `bson:"input_tokens"`
	Cached     int64           `bson:"cache_read_tokens"`
	Output     int64           `bson:"output_tokens"`
	Cost       bson.Decimal128 `bson:"cost_usd"`
	CostSource string          `bson:"cost_source"`
}

func (r *Reader) with(ctx context.Context, use func(client *mongo.Client) error) error {
	client, err := mongo.Connect(options.Client().ApplyURI(r.URL).SetServerSelectionTimeout(2 * time.Second))
	if err != nil {
		return errors.New("LLMTRACE_MONGO_URL is not a valid MongoDB connection string")
	}
	defer client.Disconnect(context.WithoutCancel(ctx))
	return use(client)
}

// Ping returns an error that says what to do when MongoDB can't be reached.
func (r *Reader) Ping(ctx context.Context) error {
	return r.with(ctx, func(client *mongo.Client) error {
		if client.Ping(ctx, nil) != nil {
			return errors.New("MongoDB can't be reached. If it runs on this machine, start it with: sudo systemctl start mongod")
		}
		return nil
	})
}

// Describe draws a trace as a tree, with the tokens and cost of its LLM calls.
func (r *Reader) Describe(ctx context.Context, traceID string) (string, error) {
	var spans []span
	err := r.with(ctx, func(client *mongo.Client) error {
		// Ids sort in the order the spans were started, which start_time can't
		// tell for two spans within a millisecond.
		found, err := client.Database(r.Database).Collection(r.Collection).Find(ctx, bson.D{{Key: "trace_id", Value: traceID}},
			options.Find().SetSort(bson.D{{Key: "start_time", Value: 1}, {Key: "_id", Value: 1}}))
		if err != nil {
			return err
		}
		return found.All(ctx, &spans)
	})
	if err != nil {
		return "", err
	}
	children := map[string][]span{}
	total := decimal.Zero
	for _, s := range spans {
		children[s.Parent] = append(children[s.Parent], s)
		total = total.Add(s.cost())
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-28s %-6s %8s %8s %8s %8s  %s\n", "STEP", "TYPE", "TIME", "INPUT", "CACHED", "OUTPUT", "COST")
	draw(&b, children, "", "")
	fmt.Fprintf(&b, "\nTotal cost $%s. Stored in %s.%s with trace_id %s.", total, r.Database, r.Collection, traceID)
	return b.String(), nil
}

func (s span) cost() decimal.Decimal {
	cost, err := decimal.NewFromString(s.Cost.String())
	if err != nil {
		return decimal.Zero
	}
	return cost
}

func draw(b *strings.Builder, children map[string][]span, parent, indent string) {
	for i, s := range children[parent] {
		branch, below := "├─ ", "│  "
		if i == len(children[parent])-1 {
			branch, below = "└─ ", "   "
		}
		if parent == "" {
			branch, below = "", ""
		}
		line := fmt.Sprintf("%-28s %-6s %8s", indent+branch+s.Name, s.Type, s.End.Sub(s.Start))
		if s.Type == "llm" {
			line += fmt.Sprintf(" %8d %8d %8d", s.Input, s.Cached, s.Output)
			if s.CostSource == "computed" || s.CostSource == "reported" {
				line += "  $" + s.cost().String()
			} else {
				line += "  " + s.CostSource
			}
		}
		if s.Status != "ok" {
			line += "  " + s.Status
		}
		b.WriteString(line + "\n")
		draw(b, children, s.ID, indent+below)
	}
}
