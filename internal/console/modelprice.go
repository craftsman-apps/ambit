package console

import (
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/craftsman-apps/ambit/internal/pricing"
)

type PriceInput struct {
	Input  string `json:"inputPerMillionTokens"`
	Output string `json:"outputPerMillionTokens"`
	// Cached is the price of cached input tokens (#523). Absent: the Model keeps the one it has. Empty: the Model has none.
	Cached *string `json:"cachedInputPerMillionTokens"`
	// CacheWrite is the price of input tokens written to the cache, with the same rule as Cached.
	CacheWrite *string `json:"cacheWriteInputPerMillionTokens"`
	Remove     bool    `json:"remove"`
}

func (c *Catalog) modelPrice(w http.ResponseWriter, r *http.Request, _ Session) {
	var m v1.Model
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &m); err != nil {
		apiErr(w, err)
		return
	}
	out := map[string]any{"price": m.Spec.Price, "suggestion": nil, "listError": "", "licenceURL": "/api/prices/licence"}
	if c.Prices != nil {
		l, lerr := c.Prices.Current()
		out["listError"] = lerr
		if s, ok := l.Suggest(m); ok {
			out["suggestion"] = s
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (c *Catalog) setModelPrice(w http.ResponseWriter, r *http.Request, s Session) {
	var in PriceInput
	if !decodeInto(w, r, &in) {
		return
	}
	prices := []string{in.Input, in.Output}
	for _, p := range []*string{in.Cached, in.CacheWrite} {
		if p != nil && *p != "" {
			prices = append(prices, *p)
		}
	}
	if !in.Remove {
		for _, p := range prices {
			if _, err := pricing.PerTokenUnits(p); err != nil || !priceRE.MatchString(p) {
				writeErr(w, http.StatusBadRequest, "a price is dollars per million tokens, like 0.15 (up to 6 digits before and after the point)")
				return
			}
		}
	}
	// priceFor is the price to store; old is the Model's price now, whose cache prices stay when the request has none.
	priceFor := func(old *v1.ModelPrice) *v1.ModelPrice {
		if in.Remove {
			return nil
		}
		p := &v1.ModelPrice{InputPerMillionTokens: in.Input, OutputPerMillionTokens: in.Output}
		if old != nil {
			p.CachedInputPerMillionTokens, p.CacheWriteInputPerMillionTokens = old.CachedInputPerMillionTokens, old.CacheWriteInputPerMillionTokens
		}
		if in.Cached != nil {
			p.CachedInputPerMillionTokens = *in.Cached
		}
		if in.CacheWrite != nil {
			p.CacheWriteInputPerMillionTokens = *in.CacheWrite
		}
		return p
	}
	var m v1.Model
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &m); err != nil {
		apiErr(w, err)
		return
	}
	before := *m.Spec.DeepCopy()
	m.Spec.Price = priceFor(m.Spec.Price)
	if c.GitOps != nil {
		c.proposeUpdate(w, r, s, "Model", "models", m.Name, before, m.Spec, m.Labels, consoleAnnotations(m.Annotations))
		return
	}
	// The controller writes the Model's status whenever budgets or rules change; a write between a read and an
	// update is a conflict. The price applies to the newest object too, so read it again and retry.
	was := before.Price
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		// A fresh object: decoding into m would keep a field that the newest object no longer has (a cleared cached price).
		var cur v1.Model
		if err := c.Client.Get(r.Context(), client.ObjectKeyFromObject(&m), &cur); err != nil {
			return err
		}
		was = cur.Spec.Price
		cur.Spec.Price = priceFor(cur.Spec.Price)
		m = cur
		// Strict: a Model definition older than the console would drop a new price field and report success.
		return c.Client.Update(r.Context(), &m, client.FieldValidation("Strict"))
	})
	if err != nil {
		if apierrors.IsConflict(err) {
			writeErr(w, http.StatusConflict, "the model kept changing while the price was saved; try again")
			return
		}
		if apierrors.IsBadRequest(err) && strings.Contains(err.Error(), "unknown field") {
			writeErr(w, http.StatusBadRequest, "the Model definition in this cluster is older than the console, so this price cannot be saved: upgrade the ambit-crds chart ("+err.Error()+")")
			return
		}
		apiErr(w, err)
		return
	}
	// A price changes what a dollar limit counts, so a change made here leaves a record (GitOps: the pull request).
	slog.Info("model price changed", "model", m.Name, "by", s.Email, priceAttr("old", was), priceAttr("new", m.Spec.Price))
	writeJSON(w, http.StatusOK, map[string]any{"price": m.Spec.Price})
}

// priceAttr is the four prices of a Model for a log line; all empty without a price.
func priceAttr(key string, p *v1.ModelPrice) slog.Attr {
	var v v1.ModelPrice
	if p != nil {
		v = *p
	}
	return slog.Group(key, "input", v.InputPerMillionTokens, "output", v.OutputPerMillionTokens,
		"cachedInput", v.CachedInputPerMillionTokens, "cacheWrite", v.CacheWriteInputPerMillionTokens)
}

// priceRE is the Model CRD's price pattern.
var priceRE = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,6})?$`)
