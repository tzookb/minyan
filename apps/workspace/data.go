package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// record holds the values of one row: strings, dates as 2027-01-31, and float64s.
type record map[string]any

type row struct {
	ID     string   `json:"id"`
	Tags   []string `json:"tags,omitempty"`
	Values record   `json:"values"`
}

type field struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // text, status, date, number or money
	// since names the date that a number of days is counted from. Such a field is worked out when it is
	// read, so it is right on any day.
	since string
}

func (f field) numeric() bool { return f.Kind == "number" || f.Kind == "money" }

type source struct {
	name   string
	fields []field
	rows   []*row
}

func (s *source) field(name string) (field, error) {
	var names []string
	for _, f := range s.fields {
		if f.Name == name {
			return f, nil
		}
		names = append(names, f.Name)
	}
	return field{}, fmt.Errorf("%s has no field %q; it has %s", s.name, name, strings.Join(names, ", "))
}

// database stands in for your CRM. To use a real one, turn a query into a call to it in run.
type database struct {
	sources []*source
	now     func() time.Time
}

// result is the answer to a query. The fields tell the page how to label and format the rows.
type result struct {
	Fields []field  `json:"fields"`
	Rows   []record `json:"rows"`
}

type query struct {
	Source string      `json:"source" enum:"customers,listings,deals,tasks"`
	Where  []condition `json:"where,omitempty" desc:"All of them have to be true"`
	SortBy string      `json:"sort_by,omitempty" desc:"A field"`
	Desc   bool        `json:"desc,omitempty" desc:"Highest first"`
	Limit  int         `json:"limit,omitempty"`
}

type condition struct {
	Field string `json:"field"`
	Op    string `json:"op" enum:"eq,ne,lt,lte,gt,gte,contains"`
	Value string `json:"value" desc:"Numbers as digits only, dates as 2027-01-31, today, today+7 or today-30"`
}

func (db *database) source(name string) (*source, error) {
	for _, s := range db.sources {
		if s.name == name {
			return s, nil
		}
	}
	return nil, fmt.Errorf("there are no %q records", name)
}

func (db *database) today() string { return db.now().Format(time.DateOnly) }

// run returns the records that match q and carry the tag. An empty tag reaches all records.
func (db *database) run(q query, tag string) (result, error) {
	src, err := db.source(q.Source)
	if err != nil {
		return result{}, err
	}
	rows := []record{}
	for _, r := range src.rows {
		if !r.reachable(tag) {
			continue
		}
		c := record{"id": r.ID}
		for _, f := range src.fields {
			c[f.Name] = r.Values[f.Name]
			if f.since != "" {
				c[f.Name] = db.daysSince(r.Values[f.since].(string))
			}
		}
		rows = append(rows, c)
	}
	for _, c := range q.Where {
		f, err := src.field(c.Field)
		if err != nil {
			return result{}, err
		}
		want, err := db.parse(f, c.Value)
		if err != nil {
			return result{}, err
		}
		rows = slices.DeleteFunc(rows, func(r record) bool { return !matches(r[f.Name], c.Op, want) })
	}
	if q.SortBy != "" {
		f, err := src.field(q.SortBy)
		if err != nil {
			return result{}, err
		}
		slices.SortStableFunc(rows, func(a, b record) int {
			if q.Desc {
				a, b = b, a
			}
			return compare(a[f.Name], b[f.Name])
		})
	}
	if q.Limit > 0 && len(rows) > q.Limit {
		rows = rows[:q.Limit]
	}
	return result{Fields: src.fields, Rows: rows}, nil
}

func (db *database) daysSince(date string) float64 {
	from, _ := time.Parse(time.DateOnly, date)
	to, _ := time.Parse(time.DateOnly, db.today())
	return to.Sub(from).Hours() / 24
}

func (db *database) update(a updateArgs, tag string) error {
	src, err := db.source(a.Source)
	if err != nil {
		return err
	}
	f, err := src.field(a.Field)
	if err != nil {
		return err
	}
	if f.since != "" {
		return fmt.Errorf("%s is counted from %s: change that", f.Name, f.since)
	}
	value, err := db.parse(f, a.Value)
	if err != nil {
		return err
	}
	for _, r := range src.rows {
		if r.ID == a.ID && r.reachable(tag) {
			r.Values[f.Name] = value
			return nil
		}
	}
	return fmt.Errorf("no %s record has the id %q", a.Source, a.ID)
}

// describe lists the fields for the system prompt.
func (db *database) describe() string {
	var b strings.Builder
	for _, s := range db.sources {
		fmt.Fprintf(&b, "- %s:", s.name)
		for i, f := range s.fields {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, " %s (%s)", f.Name, f.Kind)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (db *database) parse(f field, v string) (any, error) {
	switch f.Kind {
	case "number", "money":
		n, err := strconv.ParseFloat(strings.NewReplacer("$", "", ",", "").Replace(v), 64)
		if err != nil {
			return nil, fmt.Errorf("%s is a number, not %q", f.Name, v)
		}
		return n, nil
	case "date":
		if days, ok := strings.CutPrefix(v, "today"); ok {
			n, err := strconv.Atoi(cmp.Or(days, "0"))
			if err == nil {
				return db.now().AddDate(0, 0, n).Format(time.DateOnly), nil
			}
		}
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return nil, fmt.Errorf("%s is a date such as 2027-01-31 or today+7, not %q", f.Name, v)
		}
	}
	return v, nil
}

func (r *row) reachable(tag string) bool {
	return tag == "" || slices.Contains(r.Tags, tag)
}

func matches(have any, op string, want any) bool {
	n := compare(have, want)
	switch op {
	case "eq":
		return n == 0
	case "ne":
		return n != 0
	case "lt":
		return n < 0
	case "lte":
		return n <= 0
	case "gt":
		return n > 0
	case "gte":
		return n >= 0
	default: // contains
		return strings.Contains(strings.ToLower(fmt.Sprint(have)), strings.ToLower(fmt.Sprint(want)))
	}
}

// compare orders two values of the same field. Dates sort as text, and case doesn't matter.
func compare(a, b any) int {
	if x, ok := a.(float64); ok {
		return cmp.Compare(x, b.(float64))
	}
	return cmp.Compare(strings.ToLower(a.(string)), strings.ToLower(b.(string)))
}

// sampleData is made up. Its dates are around today.
func sampleData(now func() time.Time) *database {
	day := func(n int) string { return now().AddDate(0, 0, n).Format(time.DateOnly) }
	halls, palmetto := []string{"customer:halls"}, []string{"deal:palmetto"}
	var none []string
	return &database{now: now, sources: []*source{
		{
			name: "customers",
			fields: []field{{"name", "Name", "text", ""}, {"stage", "Stage", "status", ""}, {"looking_for", "Looking for", "text", ""},
				{"budget", "Budget", "money", ""}, {"last_contact", "Last contact", "date", ""},
				{"days_since_contact", "Days since contact", "number", "last_contact"}},
			rows: []*row{
				{"okafor", none, record{"name": "The Okafors", "stage": "Talking", "looking_for": "Waterfront, 4 bed", "budget": 1350000.0, "last_contact": day(-18)}},
				{"castillo", none, record{"name": "Ben Castillo", "stage": "Talking", "looking_for": "Condo, 2 bed", "budget": 520000.0, "last_contact": day(-2)}},
				{"fischer", none, record{"name": "Lena Fischer", "stage": "Active", "looking_for": "Waterfront, 5 bed", "budget": 2400000.0, "last_contact": day(-23)}},
				{"halls", halls, record{"name": "Marcus and Dee Hall", "stage": "Active", "looking_for": "Waterfront, 4 bed", "budget": 1800000.0, "last_contact": day(-1)}},
				{"levin", palmetto, record{"name": "Sarah Levin", "stage": "Under contract", "looking_for": "House, 3 bed", "budget": 1300000.0, "last_contact": day(0)}},
				{"amar", none, record{"name": "David Amar", "stage": "Under contract", "looking_for": "Townhouse, 3 bed", "budget": 650000.0, "last_contact": day(-3)}},
			},
		},
		{
			name: "listings",
			fields: []field{{"address", "Address", "text", ""}, {"city", "City", "text", ""}, {"price", "Price", "money", ""}, {"beds", "Beds", "number", ""},
				{"dock_depth_ft", "Dock depth (ft)", "number", ""}, {"condition", "Condition", "text", ""}, {"listed", "Listed", "date", ""},
				{"days_on_market", "Days on market", "number", "listed"}},
			rows: []*row{
				{"heron", halls, record{"address": "31 Heron Canal Rd", "city": "Delray Beach", "price": 1695000.0, "beds": 4.0, "dock_depth_ft": 7.0, "condition": "New roof", "listed": day(-9)}},
				{"mangrove", halls, record{"address": "908 Mangrove Pt", "city": "Delray Beach", "price": 1740000.0, "beds": 4.0, "dock_depth_ft": 6.5, "condition": "Renovated", "listed": day(-21)}},
				{"pelican", halls, record{"address": "12 Pelican Way", "city": "Boca Raton", "price": 1580000.0, "beds": 4.0, "dock_depth_ft": 6.0, "condition": "Move-in ready", "listed": day(-34)}},
				{"osprey", halls, record{"address": "5 Osprey Ln", "city": "Boca Raton", "price": 1995000.0, "beds": 5.0, "dock_depth_ft": 8.0, "condition": "Built 2024", "listed": day(-4)}},
				{"banyan", none, record{"address": "2210 Banyan Ct", "city": "Boca Raton", "price": 875000.0, "beds": 3.0, "dock_depth_ft": 0.0, "condition": "Original kitchen", "listed": day(-47)}},
				{"palmetto", palmetto, record{"address": "418 Palmetto Way", "city": "Delray Beach", "price": 1240000.0, "beds": 3.0, "dock_depth_ft": 0.0, "condition": "Sold as is", "listed": day(-15)}},
			},
		},
		{
			name: "deals",
			fields: []field{{"address", "Address", "text", ""}, {"buyer", "Buyer", "text", ""}, {"stage", "Stage", "status", ""}, {"price", "Price", "money", ""},
				{"commission", "Commission", "money", ""}, {"closes", "Closes", "date", ""}},
			rows: []*row{
				{"coral", none, record{"address": "77 Coral Ridge Dr", "buyer": "David Amar", "stage": "Loan approval", "price": 616000.0, "commission": 15400.0, "closes": day(22)}},
				{"palmetto", palmetto, record{"address": "418 Palmetto Way", "buyer": "Sarah Levin", "stage": "Inspection", "price": 1240000.0, "commission": 31000.0, "closes": day(43)}},
			},
		},
		{
			name:   "tasks",
			fields: []field{{"task", "Task", "text", ""}, {"about", "About", "text", ""}, {"due", "Due", "date", ""}, {"status", "Status", "status", ""}},
			rows: []*row{
				{"deposit", palmetto, record{"task": "Deposit of $25,000 reaches escrow", "about": "418 Palmetto Way", "due": day(0), "status": "Open"}},
				{"hoa", palmetto, record{"task": "Ask for the HOA approval date", "about": "418 Palmetto Way", "due": day(1), "status": "Open"}},
				{"inspection", palmetto, record{"task": "Inspection period ends", "about": "418 Palmetto Way", "due": day(12), "status": "Open"}},
				{"loan", palmetto, record{"task": "Loan approval", "about": "418 Palmetto Way", "due": day(27), "status": "Open"}},
				{"price", none, record{"task": "Talk price with the seller", "about": "2210 Banyan Ct", "due": day(0), "status": "Open"}},
				{"showing", halls, record{"task": "Second showing at Heron Canal", "about": "Marcus and Dee Hall", "due": day(2), "status": "Open"}},
			},
		},
	}}
}
