package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// problem is an error the user can do something about.
type problem string

func (p problem) Error() string { return string(p) }

const notFound = problem("it is not there any more")

type connectionState struct {
	Connection
	Saved map[string]bool `json:"saved"` // secret fields that have a value; the value is not sent
}

// routes serves the settings next to the chat (package chat has its API):
//
//	GET    /api/settings                          everything the settings screen shows
//	PUT    /api/settings                          {"instructions", "reasoning", "shell", "default"}, or some of them
//	POST   /api/connections                       {"vendor", "name", "values"}  secrets are among the values
//	PUT    /api/connections/{id}                  {"name", "values", "models"}, or some of them
//	DELETE /api/connections/{id}
//	GET    /api/connections/{id}/models           the models the vendor offers
//	POST   /api/servers                           {"name", "command" or "url", "secret"}
//	PUT    /api/servers/{id}                      the same, and "off"; also connects again
//	DELETE /api/servers/{id}
//	DELETE /api/allowed/{tool}                    ask about this tool again
//	POST   /api/open                              {"url"}  open a link in the browser
func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", a.Chat)
	handle := func(pattern string, h func(r *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := h(r); err != nil {
				fail(w, err)
				return
			}
			a.reply(w) // every change answers with the new settings
		})
	}

	handle("GET /api/settings", func(*http.Request) error { return nil })
	handle("PUT /api/settings", func(r *http.Request) error {
		var in struct {
			Instructions, Reasoning, Default *string
			Shell                            *bool
		}
		if err := read(r, &in); err != nil {
			return err
		}
		return a.change(func(s *settings) error {
			set(&s.Instructions, in.Instructions)
			set(&s.Reasoning, in.Reasoning)
			set(&s.Default, in.Default)
			set(&s.Shell, in.Shell)
			return nil
		})
	})

	handle("POST /api/connections", func(r *http.Request) error {
		var in struct {
			Vendor, Name string
			Values       values
		}
		if err := read(r, &in); err != nil {
			return err
		}
		vd, ok := findVendor(in.Vendor)
		if !ok {
			return problem("unknown vendor")
		}
		return a.change(func(s *settings) error {
			c := Connection{Vendor: vd.ID, Name: strings.TrimSpace(in.Name), Values: values{}, Models: []choice{}}
			if c.Name == "" {
				c.Name = vd.Name
			}
			c.ID = newID(vd.ID, func(id string) bool { _, taken := findConnection(*s, id); return taken })
			if err := a.fill(&c, vd, in.Values); err != nil {
				return err
			}
			s.Connections = append(s.Connections, c)
			return nil
		})
	})
	handle("PUT /api/connections/{id}", func(r *http.Request) error {
		var in struct {
			Name   *string
			Values values
			Models *[]choice
		}
		if err := read(r, &in); err != nil {
			return err
		}
		return a.change(func(s *settings) error {
			i := slices.IndexFunc(s.Connections, func(c Connection) bool { return c.ID == r.PathValue("id") })
			if i < 0 {
				return notFound
			}
			c := s.Connections[i]
			vd, ok := findVendor(c.Vendor)
			if !ok {
				return notFound
			}
			set(&c.Name, in.Name)
			set(&c.Models, in.Models)
			if err := a.fill(&c, vd, in.Values); err != nil {
				return err
			}
			s.Connections[i] = c
			return nil
		})
	})
	handle("DELETE /api/connections/{id}", func(r *http.Request) error {
		id := r.PathValue("id")
		return a.change(func(s *settings) error {
			c, ok := findConnection(*s, id)
			if !ok {
				return notFound
			}
			vd, _ := findVendor(c.Vendor)
			for _, f := range vd.Fields {
				if f.Secret {
					if err := a.keys.Set(secretName(id, f.ID), ""); err != nil {
						return err
					}
				}
			}
			s.Connections = slices.DeleteFunc(s.Connections, func(c Connection) bool { return c.ID == id })
			return nil
		})
	})
	mux.HandleFunc("GET /api/connections/{id}/models", func(w http.ResponseWriter, r *http.Request) {
		c, ok := findConnection(a.settings(), r.PathValue("id"))
		vd, known := findVendor(c.Vendor)
		if !ok || !known {
			fail(w, notFound)
			return
		}
		v, err := a.values(c, vd)
		if err != nil {
			fail(w, problem(err.Error()))
			return
		}
		models, err := listModels(r.Context(), vd, v)
		if err != nil {
			fail(w, problem(err.Error()))
			return
		}
		send(w, models)
	})

	type serverInput struct {
		Name, Command, URL, Secret *string
		Off                        *bool
	}
	apply := func(s *Server, in serverInput) error {
		set(&s.Name, in.Name)
		set(&s.Command, in.Command)
		set(&s.URL, in.URL)
		set(&s.Off, in.Off)
		// Part of tool names, where vendors allow little else.
		if s.Name = strings.Trim(notInNames.ReplaceAllString(s.Name, "_"), "_"); s.Name == "" {
			return problem("give the server a name")
		}
		if len(s.Name) > 24 {
			return problem("use a shorter name, up to 24 letters")
		}
		if s.URL = strings.TrimSpace(s.URL); s.URL != "" {
			if u, err := url.Parse(s.URL); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
				return problem("the address has to start with https:// or http://")
			}
			s.Command = ""
			return nil
		}
		if _, err := splitCommand(s.Command); err != nil {
			return problem(err.Error())
		}
		return nil
	}
	nameTaken := func(s settings, server Server) error {
		for _, o := range s.Servers {
			if o.ID != server.ID && strings.EqualFold(o.Name, server.Name) {
				return problem("another server has this name")
			}
		}
		return nil
	}
	handle("POST /api/servers", func(r *http.Request) error {
		var in serverInput
		if err := read(r, &in); err != nil {
			return err
		}
		var s Server
		if err := apply(&s, in); err != nil {
			return err
		}
		if err := a.change(func(set *settings) error {
			if err := nameTaken(*set, s); err != nil {
				return err
			}
			s.ID = newID(s.Name, func(id string) bool {
				return slices.ContainsFunc(set.Servers, func(s Server) bool { return s.ID == id })
			})
			if in.Secret != nil {
				if err := a.keys.Set("server/"+s.ID, *in.Secret); err != nil {
					return err
				}
			}
			set.Servers = append(set.Servers, s)
			return nil
		}); err != nil {
			return err
		}
		a.connect(s)
		return nil
	})
	handle("PUT /api/servers/{id}", func(r *http.Request) error {
		var in serverInput
		if err := read(r, &in); err != nil {
			return err
		}
		var s Server
		if err := a.change(func(set *settings) error {
			i := slices.IndexFunc(set.Servers, func(s Server) bool { return s.ID == r.PathValue("id") })
			if i < 0 {
				return notFound
			}
			s = set.Servers[i]
			if err := apply(&s, in); err != nil {
				return err
			}
			if err := nameTaken(*set, s); err != nil {
				return err
			}
			if old := set.Servers[i]; s.Command != old.Command || s.URL != old.URL || s.Name != old.Name {
				forget(set, old) // it may be another program now
			}
			if in.Secret != nil {
				if err := a.keys.Set("server/"+s.ID, *in.Secret); err != nil {
					return err
				}
			}
			set.Servers[i] = s
			return nil
		}); err != nil {
			return err
		}
		a.connect(s)
		return nil
	})
	handle("DELETE /api/servers/{id}", func(r *http.Request) error {
		id := r.PathValue("id")
		if err := a.change(func(set *settings) error {
			i := slices.IndexFunc(set.Servers, func(s Server) bool { return s.ID == id })
			if i < 0 {
				return notFound
			}
			forget(set, set.Servers[i])
			set.Servers = slices.Delete(set.Servers, i, i+1)
			return a.keys.Set("server/"+id, "")
		}); err != nil {
			return err
		}
		a.servers.disconnect(id)
		return nil
	})

	handle("DELETE /api/allowed/{tool}", func(r *http.Request) error {
		return a.change(func(s *settings) error {
			s.Allowed = slices.DeleteFunc(s.Allowed, func(t string) bool { return t == r.PathValue("tool") })
			return nil
		})
	})

	mux.HandleFunc("POST /api/open", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ URL string }
		if err := read(r, &in); err != nil {
			fail(w, err)
			return
		}
		// Only what a browser opens: other schemes start programs.
		u, err := url.Parse(in.URL)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "mailto" {
			fail(w, problem("this link can't be opened"))
			return
		}
		if err := a.opts.OpenURL(u.String()); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// fill puts values into c, and the secret ones among them with the keys.
func (a *App) fill(c *Connection, vd vendor, in values) error {
	next := values{}
	for _, f := range vd.Fields {
		v, given := in[f.ID]
		v = strings.TrimSpace(v)
		switch {
		case f.Secret && given:
			if err := a.keys.Set(secretName(c.ID, f.ID), v); err != nil {
				return err
			}
		case f.Secret:
		case given:
			next[f.ID] = v
		default:
			next[f.ID] = c.Values[f.ID]
		}
	}
	c.Values = next
	return nil
}

// forget asks about the tools of a server again.
func forget(set *settings, s Server) {
	set.Allowed = slices.DeleteFunc(set.Allowed, func(tool string) bool { return strings.HasPrefix(tool, s.Name+"__") })
}

func (a *App) reply(w http.ResponseWriter) {
	s := a.settings()
	out := struct {
		Instructions string            `json:"instructions"`
		Reasoning    string            `json:"reasoning"`
		Shell        bool              `json:"shell"`
		Default      string            `json:"default"`
		Allowed      []string          `json:"allowed"`
		Vendors      []vendor          `json:"vendors"`
		Connections  []connectionState `json:"connections"`
		Servers      []ServerState     `json:"servers"`
		Keys         string            `json:"keys"` // keychain or file
	}{s.Instructions, s.Reasoning, s.Shell, s.Default, append([]string{}, s.Allowed...), vendors, []connectionState{}, []ServerState{}, a.keys.Place()}
	for _, c := range s.Connections {
		state := connectionState{Connection: c, Saved: map[string]bool{}}
		vd, _ := findVendor(c.Vendor)
		for _, f := range vd.Fields {
			if f.Secret {
				v, _ := a.keys.Get(secretName(c.ID, f.ID))
				state.Saved[f.ID] = v != ""
			}
		}
		out.Connections = append(out.Connections, state)
	}
	for _, server := range s.Servers {
		state := a.servers.state(server)
		secret, _ := a.keys.Get("server/" + server.ID)
		state.Secret = secret != ""
		out.Servers = append(out.Servers, state)
	}
	send(w, out)
}

func set[T any](to *T, v *T) {
	if v != nil {
		*to = *v
	}
}

func read(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v); err != nil {
		return problem("bad request: " + err.Error())
	}
	return nil
}

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	var p problem
	if errors.As(err, &p) {
		if code = http.StatusBadRequest; p == notFound {
			code = http.StatusNotFound
		}
	}
	http.Error(w, err.Error(), code)
}
