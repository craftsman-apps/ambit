package console

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The App page (issue 489), admins only: one app (a Connection), the servers that use it and the people who connected it.
// Its actions are the routes that the Apps table already has.

// AppPage is the answer of GET /api/apps/{name}/page.
type AppPage struct {
	AppView
	CallbackURL     string      `json:"callbackURL"`
	ClientSecretSet bool        `json:"clientSecretSet"` // whether one is set; never its value or its name
	Servers         []AppServer `json:"servers"`
	People          []AppPerson `json:"people"`
}

type AppServer struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

type AppPerson struct {
	Email       string    `json:"email"`
	Person      string    `json:"person"` // for the link to their page
	ConnectedAt time.Time `json:"connectedAt"`
	CheckedAt   time.Time `json:"checkedAt"`
	State       string    `json:"state"`
}

func (c *Catalog) appPage(w http.ResponseWriter, r *http.Request, _ Session) {
	w.Header().Set("Cache-Control", "no-store")
	var conn v1.Connection
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &conn); err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, http.StatusNotFound, "no app named "+r.PathValue("name"))
		} else {
			serverErr(w, err)
		}
		return
	}
	servers, err := c.servers(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	out := AppPage{AppView: c.appViewIn(conn, servers), CallbackURL: c.callbackURL(), ClientSecretSet: conn.Spec.ClientSecretRef.Name != "",
		Servers: []AppServer{}, People: []AppPerson{}}
	for _, s := range servers {
		if s.Spec.Connection == conn.Name {
			out.Servers = append(out.Servers, AppServer{Name: s.Name, DisplayName: s.Spec.DisplayName})
		}
	}
	if out.People, err = c.appPeople(r.Context(), conn.Name); err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// appPeople are the present holders who connected the app: a connection of an earlier holder of an address, or of an erased
// person, is not listed.
func (c *Catalog) appPeople(ctx context.Context, app string) ([]AppPerson, error) {
	out := []AppPerson{}
	if c.Conns == nil || c.Keys == nil {
		return out, nil
	}
	grants, err := c.Conns.Store.ListAny(ctx, "")
	if err != nil {
		return nil, err
	}
	// What holder reads for one address is read once here, so that the reads do not grow with the number of people.
	owners, err := c.Keys.ownerRecords(ctx)
	if err != nil {
		return nil, err
	}
	byEmail := map[string]Owner{}
	for _, o := range owners {
		byEmail[o.Email] = o
	}
	erased, err := readErasures(ctx, c.Erased)
	if err != nil {
		return nil, err
	}
	window, err := c.Keys.migrationWindowOpen(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range slices.DeleteFunc(grants, func(g *Grant) bool { return g.Connection != app }) {
		o, ok := byEmail[g.Email]
		if !ok || o.Kind != "" {
			continue
		}
		h := holderOf(o)
		if erased.covers(g.Email, h.since) {
			continue
		}
		h.adopts = window && adoptsLegacy(o, h.Person)
		if h.is(g.Person) {
			out = append(out, AppPerson{Email: g.Email, Person: h.Person, ConnectedAt: g.ConnectedAt, CheckedAt: g.CheckedAt, State: g.State})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Email < out[j].Email })
	return out, nil
}
