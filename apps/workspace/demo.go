package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// The questions that the page suggests. A model answers anything; -demo only knows these.
const (
	askBusiness = "How is my business doing?"
	askBuyers   = "Show my waterfront buyers by budget, and who I haven't talked to"
	askBudget   = "The Halls raised their budget to $2.6M"
	askDue      = "What's due first?"
	askDeposit  = "Escrow has the deposit"
	askHomes    = "Which homes fit them?"
)

// demoReply is a tool call that a model would make, and what it says after it.
type demoReply struct {
	tool string
	args any
	text string
}

// demoReplies are written by hand, once. Without -demo there is nothing like this: the model writes the
// program of each view while you wait. The rest of the app can't tell the difference.
var demoReplies = map[string]demoReply{
	askBusiness: {"show_view", showArgs{"business", "My business", `root = View([figures, pipeline, sitting, next])
figures = Metrics([commission, closing, due])
commission = Metric("Commission under contract", @Sum(deals.rows.commission), "money")
closing = Metric("Deals closing", @Count(deals.rows))
due = Metric("Tasks due", @Count(tasks.rows))
deals = Query("find_records", {source: "deals"}, {fields: [], rows: []})
tasks = Query("find_records", {source: "tasks", where: [{field: "due", op: "lte", value: "today"}, {field: "status", op: "eq", value: "Open"}]}, {fields: [], rows: []})
pipeline = Board(customers, "stage", ["name", "looking_for", "budget"], "Pipeline")
customers = Query("find_records", {source: "customers"}, {fields: [], rows: []})
sitting = Bars(listings, "address", "days_on_market", "Listings that are sitting")
listings = Query("find_records", {source: "listings", sort_by: "days_on_market", desc: true, limit: 4}, {fields: [], rows: []})
next = Actions([buyers])
buyers = Button("See waterfront buyers", @ToAssistant("` + askBuyers + `"))
`}, "Two things need you today: Sarah's deposit, and the price talk on Banyan Ct, which has been on the market the longest."},

	askBuyers: {"show_view", showArgs{"waterfront-buyers", "Waterfront buyers", `root = View([list, quiet, tip, next])
list = Table(buyers, ["name", "budget", "looking_for", "days_since_contact"])
buyers = Query("find_records", {source: "customers", where: [{field: "looking_for", op: "contains", value: "waterfront"}], sort_by: "budget", desc: true}, {fields: [], rows: []})
quiet = Bars(contact, "name", "days_since_contact", "Days since you talked")
contact = Query("find_records", {source: "customers", where: [{field: "looking_for", op: "contains", value: "waterfront"}], sort_by: "days_since_contact", desc: true}, {fields: [], rows: []})
tip = Note("Call " + @First(contact.rows).name + " first: " + @First(contact.rows).days_since_contact + " days without hearing from you.")
next = Actions([raise])
raise = Button("Raise the Halls to $2.6M", @ToAssistant("` + askBudget + `"))
`}, "Lena Fischer and the Okafors have both gone quiet. I'd start with Lena."},

	askBudget: {"update_record", updateArgs{"customers", "halls", "budget", "2600000"},
		"Saved. Every view with their budget in it has changed too."},

	askDue: {"show_view", showArgs{"timeline", "What's due", `root = View([figures, timeline, next])
figures = Metrics([price, commission, open])
price = Metric("Price", @Sum(deal.rows.price), "money")
commission = Metric("Your commission", @Sum(deal.rows.commission), "money")
open = Metric("Open tasks", @Count(@Filter(tasks.rows, "status", "==", "Open")))
deal = Query("find_records", {source: "deals"}, {fields: [], rows: []})
tasks = Query("find_records", {source: "tasks", sort_by: "due"}, {fields: [], rows: []})
timeline = Table(tasks, ["due", "task", "status"], "Timeline")
next = Actions([received])
received = Button("Mark deposit received", @ToAssistant("` + askDeposit + `"))
`}, "The deposit is due today, so check with escrow first. The HOA approval date is next."},

	askDeposit: {"update_record", updateArgs{"tasks", "deposit", "status", "Done"},
		"Marked as done. The HOA approval date is next, due tomorrow."},

	askHomes: {"show_view", showArgs{"homes", "Homes for the Halls", `root = View([fits, prices, tip])
fits = Table(homes, ["address", "city", "price", "dock_depth_ft", "condition"], "In budget, dock of 6 ft or more")
homes = Query("find_records", {source: "listings", where: [{field: "price", op: "lte", value: "1800000"}, {field: "dock_depth_ft", op: "gte", value: "6"}], sort_by: "dock_depth_ft", desc: true}, {fields: [], rows: []})
prices = Bars(all, "address", "price", "Price")
all = Query("find_records", {source: "listings", sort_by: "price"}, {fields: [], rows: []})
tip = Note("5 Osprey Ln has the deepest dock, but is above their budget.")
`}, "Heron Canal is the best fit: the deepest dock in budget, and a new roof."},
}

// demoModel stands in for the model: it answers the questions above, a few letters at a time with a
// pause between them.
func demoModel(pause time.Duration) minyan.StreamFn {
	return func(ctx context.Context, _ minyan.Model, req minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
		var question string
		for _, m := range req.Messages {
			if m.Role == provider.RoleUser && len(m.Content) > 0 {
				question = m.Content[0].Text
			}
		}
		reply, known := demoReplies[question]
		text := reply.text
		if !known {
			text = "This is the demo, which only knows the suggested questions. Set ANTHROPIC_API_KEY and leave out -demo to ask anything."
		}

		id := fmt.Sprintf("call_%d", len(req.Messages))
		msg := minyan.Assistant("")
		event := func(e minyan.StreamEvent) { e.Partial = &msg; on(e) }
		write := func(s string, piece func(string)) {
			for len(s) > 0 && ctx.Err() == nil {
				n := min(16, len(s))
				piece(s[:n])
				s = s[n:]
				time.Sleep(pause)
			}
		}
		event(minyan.StreamEvent{Type: minyan.StreamStart})
		if known && req.Messages[len(req.Messages)-1].Role != provider.RoleTool {
			var b strings.Builder
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			_ = enc.Encode(reply.args)
			args := strings.TrimSpace(b.String())
			msg.StopReason = minyan.StopToolUse
			event(minyan.StreamEvent{Type: minyan.StreamToolCallStart, ToolCallID: id, ToolName: reply.tool})
			write(args, func(s string) {
				event(minyan.StreamEvent{Type: minyan.StreamToolCallDelta, ToolCallID: id, ToolName: reply.tool, Delta: s})
			})
			msg.Content = minyan.Parts{{Type: provider.PartToolCall, ToolCallID: id, ToolName: reply.tool, ToolInput: json.RawMessage(args)}}
		} else {
			write(text, func(s string) { event(minyan.StreamEvent{Type: minyan.StreamTextDelta, Delta: s}) })
			msg.Content = minyan.Parts{minyan.Text(text)}
		}
		if ctx.Err() != nil {
			return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopAborted, ErrorMessage: "Request was aborted"}
		}
		return msg
	}
}
