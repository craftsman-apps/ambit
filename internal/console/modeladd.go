package console

// Add model (docs/providers.md): an admin adds a Model in the console. The provider API key is typed in the
// console, or the Model names an existing Secret ambit-llm-*, or (Bedrock, VertexAI) the gateway's cloud identity.
//
// A typed key goes only into Secret ambit-llm-<name>. The Secret also records the operation and the GitOps
// branch, so a retry repeats the same addition and a half-done one is listed ("unfinished"), never hidden.
// The key is never read back, logged, returned or put in Git. redact() is a second guard on every message that
// can pass near it.

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/apprecord"
	"github.com/craftsman-apps/ambit/internal/validate"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	llmSecretPrefix  = "ambit-llm-"
	modelSecretLabel = "ambitproject.dev/model-secret" // not one of the ambit-keys-writer selector labels (ambitproject.dev/key*)
	modelInputKey    = "ambitproject.dev/model-input"
)

var branchRetryRE = regexp.MustCompile(`-r[0-9]+$`)

var azureResourceNameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])$`)

// maxModelNamePasses stops the loop that tries derived model names.
const maxModelNamePasses = 10

var branchOpRE = regexp.MustCompile(`^[a-z0-9]{6,32}(-r[0-9]+)?$`)

type ModelAddInput struct {
	Operation string `json:"operation"`
	// DisplayName is what the console shows: any characters, 1 to 100. Name is the object name: the console makes it
	// from DisplayName (names.go) unless the caller sends one (an API call, a script).
	DisplayName string `json:"displayName"`
	Name        string `json:"name"`
	Provider    string `json:"provider"`
	Model       string `json:"model"`
	BaseURL     string `json:"baseURL,omitempty"`
	// Formats only with provider OpenAI and a baseURL (self-hosted).
	Formats  []v1.ModelFormat     `json:"formats,omitempty"`
	Azure    *v1.AzureSettings    `json:"azure,omitempty"`
	Bedrock  *v1.BedrockSettings  `json:"bedrock,omitempty"`
	VertexAI *v1.VertexAISettings `json:"vertexai,omitempty"`
	// Credentials is "entered" (ModelKeys), "existing" (SecretName) or "cloud" (Bedrock and VertexAI only).
	Credentials string `json:"credentials"`
	ModelKeys
	SecretName string `json:"secretName,omitempty"`
}

// UnfinishedModel is a console-created key Secret whose Model does not exist.
type UnfinishedModel struct {
	Secret      string            `json:"secret"`
	Model       string            `json:"model"`
	Operation   string            `json:"operation"`
	PullRequest *PullRequestState `json:"pullRequest,omitempty"`
	// Deleted: the model was deleted by a merged pull request of the console (GitOps mode); its key stayed.
	Deleted bool `json:"deleted,omitempty"`
}

// modelProviders are the CRD's provider enum (api/v1alpha1/types.go); a test compares the two.
var modelProviders = []string{"Anthropic", "Azure", "Baseten", "Bedrock", "Cerebras", "Cohere", "Deepinfra", "Deepseek", "Fireworks", "Gemini",
	"Groq", "Huggingface", "Meta", "Mistral", "OpenAI", "Openrouter", "TogetherAI", "VertexAI", "XAI"}

func cloudOnly(provider string) bool { return provider == "Bedrock" || provider == "VertexAI" }

// redact removes each key (and its base64 form, which a Secret dump shows) from a message.
func redact(msg string, keys ...string) string {
	for _, key := range keys {
		if key == "" {
			continue
		}
		msg = strings.ReplaceAll(msg, key, "[key]")
		msg = strings.ReplaceAll(msg, base64.StdEncoding.EncodeToString([]byte(key)), "[key]")
	}
	return msg
}

func modelBranch(in ModelAddInput) string {
	return branchPrefix + "add-model-" + in.Name + "-" + in.Operation
}

// storedInput is the input without the key: what the Secret records for a retry.
func (in ModelAddInput) storedInput() string {
	in.ModelKeys = ModelKeys{}
	b, _ := json.Marshal(in)
	return string(b)
}

// check validates what needs no cluster; the CRD's own rules run later, in the dry-run create. Every error names
// the form field it belongs to.
func (in *ModelAddInput) check() error {
	in.ModelKeys.trim()
	in.Model = strings.TrimSpace(in.Model)
	if !validOperation(in.Operation) {
		return errors.New("The form is out of date. Reload the page and try again.")
	}
	if in.Name != "" {
		if !nameRE.MatchString(in.Name) || len(in.Name) > 63 {
			return badField("name", "The object name must be lowercase letters, digits and dashes, starting and ending with a letter or digit, at most 63 characters.")
		}
	}
	if in.DisplayName != "" || in.Name == "" {
		var err *fieldError
		if in.DisplayName, err = checkDisplayName("displayName", "name", in.DisplayName); err != nil {
			return err
		}
	}
	if in.Azure != nil {
		in.Azure.ResourceName = strings.TrimSpace(in.Azure.ResourceName) // a pasted name often has a space at its end
	}
	switch {
	case !slices.Contains(modelProviders, in.Provider):
		return badField("provider", "Choose a provider from the list.")
	case in.Provider == "Azure" && in.Azure != nil && !azureResourceNameRE.MatchString(in.Azure.ResourceName):
		// The same rule as the CRD (api/v1alpha1/types.go), so the reason comes with the field and not from Kubernetes.
		return badField("azureResourceName", "The Azure resource name must be lowercase letters, digits and dashes, 2 to 64 characters, starting and ending with a letter or digit.")
	case in.Model == "":
		return badField("model", "Give the model ID: the name the provider uses for the model, for example gpt-5.2.")
	}
	if in.BaseURL != "" {
		if hasUserInfo(in.BaseURL) {
			return badField("baseURL", "The base URL "+noUserInfo+".")
		}
		if !validURL(in.BaseURL) {
			return badField("baseURL", "The base URL must look like http://vllm.models.svc:8000/v1: http or https, a host, and the API path.")
		}
	}
	switch in.Credentials {
	case "entered":
		if _, err := in.ModelKeys.entries(in.Provider); err != nil {
			var fe *fieldError // a reason that belongs to one key field names it; the others are about the key as a whole
			if errors.As(err, &fe) {
				return fe
			}
			return &fieldError{Field: "key", Msg: err.Error()}
		}
	case "existing":
		if !strings.HasPrefix(in.SecretName, llmSecretPrefix) {
			return badField("secretName", "Choose a Secret whose name starts with %s.", llmSecretPrefix)
		}
	case "cloud":
		if !cloudOnly(in.Provider) {
			return badField("credentials", "The gateway's cloud identity is only for Bedrock and Vertex AI. Enter a key or choose a Secret.")
		}
	default:
		return badField("credentials", "Choose how the provider key is given: enter it, use an existing Secret, or use the gateway's cloud identity.")
	}
	if in.Credentials != "entered" && !in.ModelKeys.empty() || in.Credentials != "existing" && in.SecretName != "" {
		return badField("credentials", "A key or Secret name was sent that the chosen way of giving the key does not use.")
	}
	return nil
}

// opSuffixes are the suffixes tried, in order, when the plain name is taken. They come from the operation ID, so a
// retry of the same form makes the same choice.
func opSuffixes(op string) []string {
	var out []string
	for _, n := range []int{suffixLen, 6, 12} {
		if n <= len(op) && (len(out) == 0 || len(out[len(out)-1]) < n) {
			out = append(out, op[:n])
		}
	}
	return out
}

// modelNameTaken: an object of another operation has the name (a Model, the key Secret, or an open pull request).
func (c *Catalog) modelNameTaken(ctx context.Context, in ModelAddInput, name string) (bool, error) {
	var cur v1.Model
	switch err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &cur); {
	case err == nil:
		return cur.Annotations[operationKey] != in.Operation, nil
	case !apierrors.IsNotFound(err):
		return false, err
	}
	if in.Credentials == "entered" {
		switch sec, err := c.secretMeta(ctx, llmSecretPrefix+name); {
		case err == nil:
			return sec.Annotations[operationKey] != in.Operation, nil
		case !apierrors.IsNotFound(err):
			return false, err
		}
	}
	if c.GitOps != nil {
		in.Name = name
		prs, err := c.openModelPRs(ctx, in)
		if err != nil {
			return false, err
		}
		return slices.ContainsFunc(prs, func(pr PullRequest) bool { return !strings.HasPrefix(pr.Branch, modelBranch(in)) }), nil
	}
	return false, nil
}

func (c *Catalog) modelFrom(in ModelAddInput, by string) *v1.Model {
	m := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: in.Name, Namespace: c.Namespace,
		Annotations: map[string]string{createdByKey: by, operationKey: in.Operation}},
		Spec: v1.ModelSpec{DisplayName: in.DisplayName, Provider: in.Provider, Model: strings.TrimSpace(in.Model), BaseURL: in.BaseURL, Formats: in.Formats,
			Azure: in.Azure, Bedrock: in.Bedrock, VertexAI: in.VertexAI}}
	switch in.Credentials {
	case "entered":
		m.Spec.CredentialsRef = &v1.SecretRef{Name: llmSecretPrefix + in.Name}
	case "existing":
		m.Spec.CredentialsRef = &v1.SecretRef{Name: in.SecretName}
	}
	return m
}

func (c *Catalog) addModel(w http.ResponseWriter, r *http.Request, s Session) {
	var in ModelAddInput
	if !decodeInto(w, r, &in) {
		return
	}
	in.ModelKeys.trim()
	keys := in.ModelKeys.secrets()
	if err := in.check(); err != nil {
		var fe *fieldError
		if errors.As(err, &fe) {
			writeFieldErr(w, &fieldError{Field: fe.Field, Msg: redact(fe.Msg, keys...)})
		} else {
			writeErr(w, http.StatusBadRequest, redact(err.Error(), keys...))
		}
		return
	}
	ctx := r.Context()
	if in.Name != "" {
		c.addModelNamed(w, r, s, in, keys, false)
		return
	}
	// The console derives the name. The operation's own model comes first (a retry must find it, even when the plain
	// name became free again). Another writer can take the chosen name before this request writes: the next name is tried.
	cands := nameCandidates(in.DisplayName, 63, "model", opSuffixes(in.Operation))
	if own, err := c.operationModelName(ctx, in); err != nil {
		serverErr(w, err)
		return
	} else if own != "" {
		cands = []string{own}
	}
	retriedOwn := false
	for pass := 0; ; pass++ {
		if pass >= maxModelNamePasses { // each pass either takes a name off the list or follows another writer's name: this is a safety stop
			writeErr(w, http.StatusConflict, "no free name for this model was found; choose another name")
			return
		}
		name, err := pickName(cands, func(n string) (bool, error) { return c.modelNameTaken(ctx, in, n) })
		if err != nil {
			if errors.Is(err, errNoFreeName) {
				writeFieldErr(w, badField("displayName", "%s", errNoFreeName.Error()))
			} else {
				serverErr(w, err)
			}
			return
		}
		in.Name = name
		if !c.addModelNamed(w, r, s, in, keys, true) {
			return
		}
		// The name was taken in the meantime. A request of this same operation that ran at the same moment may have taken
		// it: then its name is this operation's, and the retry of it finds that model.
		if own, err := c.operationModelName(ctx, in); err != nil {
			serverErr(w, err)
			return
		} else if own == name && retriedOwn {
			// The name that this operation used before is taken by someone else now, and this operation's own key (or pull
			// request) still holds it: trying it again would never end. The person chooses another name.
			writeErr(w, http.StatusConflict, "the name "+name+", which this operation used before, is taken; choose another name, or remove the key under Keys without a model")
			return
		} else if own != "" {
			// One retry with the operation's own name: when a twin request of this operation took the name, the retry finds
			// its model and answers with it.
			retriedOwn = own == name
			cands = []string{own}
			continue
		}
		cands = cands[slices.Index(cands, name)+1:]
	}
}

// operationModelName is the name that this operation already used: a Model it added, the key Secret it made for one
// (Direct mode keeps both), or the pull request branch it opened (GitOps). "" when there is none.
func (c *Catalog) operationModelName(ctx context.Context, in ModelAddInput) (string, error) {
	if in.Operation == "" {
		return "", nil
	}
	var ms v1.ModelList
	if err := c.Client.List(ctx, &ms, client.InNamespace(c.Namespace)); err != nil {
		return "", err
	}
	for _, m := range ms.Items {
		if m.Annotations[operationKey] == in.Operation {
			return m.Name, nil
		}
	}
	var secs metav1.PartialObjectMetadataList
	secs.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("SecretList"))
	if err := c.Client.List(ctx, &secs, client.InNamespace(c.Namespace), client.HasLabels{modelSecretLabel}); err != nil {
		return "", err
	}
	for _, sec := range secs.Items {
		if sec.Annotations[operationKey] == in.Operation && sec.Labels[modelSecretLabel] != "" {
			return sec.Labels[modelSecretLabel], nil
		}
	}
	if c.GitOps != nil {
		prs, err := c.GitOps.Repo.OpenPullRequests(ctx)
		if err != nil {
			return "", err
		}
		for _, pr := range prs {
			if rest, ok := strings.CutPrefix(pr.Branch, branchPrefix+"add-model-"); ok {
				// A closed pull request moves the operation to a branch that ends in -r<unix time>.
				rest = branchRetryRE.ReplaceAllString(rest, "")
				if name, ok := strings.CutSuffix(rest, "-"+in.Operation); ok && name != "" {
					return name, nil
				}
			}
		}
	}
	return "", nil
}

// addModelNamed adds the model under in.Name. It returns true, having written nothing, when the name was taken by
// another writer in the meantime and the console derived it (derived): the caller then tries the next name.
func (c *Catalog) addModelNamed(w http.ResponseWriter, r *http.Request, s Session, in ModelAddInput, keys []string, derived bool) (nameTaken bool) {
	ctx := r.Context()
	m := c.modelFrom(in, s.Email)
	c.modelOps.Store(in.Operation, true) // the unfinished list skips an operation whose request is still running
	defer c.modelOps.Delete(in.Operation)

	// A Model of this name: the same operation retried (done, if it has the same settings), or another Model (refused).
	var cur v1.Model
	switch err := c.Client.Get(ctx, client.ObjectKeyFromObject(m), &cur); {
	case err == nil && cur.Annotations[operationKey] == in.Operation:
		if !sameModel(cur, *m) {
			writeErr(w, http.StatusConflict, "operation "+in.Operation+" already added model "+in.Name+" with other settings")
			return false
		}
		writeJSON(w, http.StatusOK, modelView(cur))
		return false
	case err == nil && derived:
		return true
	case err == nil:
		writeErr(w, http.StatusConflict, "a model named "+in.Name+" already exists; choose another name")
		return false
	case !apierrors.IsNotFound(err):
		serverErr(w, err)
		return false
	}
	if in.Credentials == "existing" {
		var sec metav1.PartialObjectMetadata
		sec.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
		if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: in.SecretName}, &sec); apierrors.IsNotFound(err) {
			writeErr(w, http.StatusBadRequest, "no Secret named "+in.SecretName+" in "+c.Namespace)
			return false
		} else if err != nil {
			serverErr(w, err)
			return false
		}
	}
	if c.GitOps != nil {
		prs, err := c.openModelPRs(ctx, in)
		if err != nil {
			slog.Error("add model: list pull requests", "model", in.Name, "err", err)
			writeErr(w, http.StatusBadGateway, "could not read pull requests from "+c.GitOps.Repository)
			return false
		}
		for _, pr := range prs {
			if strings.HasPrefix(pr.Branch, modelBranch(in)) {
				writeJSON(w, http.StatusAccepted, Proposed{PullRequest: pr}) // this operation's own pull request
				return false
			}
		}
		if len(prs) > 0 && derived {
			return true
		}
		if len(prs) > 0 {
			writeErr(w, http.StatusConflict, "an open pull request already adds a model named "+in.Name+": "+prs[0].URL)
			return false
		}
	}
	// Nothing is written before the Model passes every CRD rule. Direct mode asks the API server for a dry-run
	// create. GitOps mode never writes a Model, so the console has no create right: it uses the offline validator
	// that `ambit validate` and ProposeObjects use.
	if c.GitOps == nil {
		if err := c.Client.Create(ctx, m.DeepCopy(), client.DryRunAll); err != nil {
			if apierrors.IsAlreadyExists(err) && derived {
				return true
			}
			if apierrors.IsAlreadyExists(err) {
				writeErr(w, http.StatusConflict, "a model named "+in.Name+" already exists; choose another name")
			} else {
				apiErrRedacted(w, err, keys...)
			}
			return false
		}
	} else if problems, err := validateModelOffline(ctx, m); err != nil {
		slog.Error("add model: validator", "model", in.Name, "err", err)
		writeErr(w, http.StatusInternalServerError, "the console could not check the model")
		return false
	} else if len(problems) > 0 {
		writeErr(w, http.StatusBadRequest, (&InvalidChange{Problems: problems}).Error())
		return false
	}

	var created *corev1.Secret // set only when this request created the Secret
	if in.Credentials == "entered" {
		var status int
		var err error
		if created, status, err = c.ensureModelSecret(ctx, s, in); err != nil {
			if status == http.StatusConflict && derived { // a Secret of another operation has the name: the next name
				return true
			}
			slog.Error("add model: key secret", "model", in.Name, "operation", in.Operation, "err", redact(err.Error(), keys...))
			writeErr(w, status, redact(err.Error(), keys...))
			return false
		}
	}
	if c.GitOps != nil {
		return c.proposeModel(w, r, s, in, m, created, derived)
	}
	if err := c.Client.Create(ctx, m); err != nil {
		slog.Error("add model", "model", in.Name, "operation", in.Operation, "err", redact(err.Error(), keys...))
		// The error may hide a Model that was stored (canceled request, timeout, a concurrent retry of this operation).
		// Look again, without the request's context, before deleting the Secret.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		var got v1.Model
		switch gerr := c.Client.Get(lctx, client.ObjectKeyFromObject(m), &got); {
		case gerr == nil && got.Annotations[operationKey] == in.Operation && sameModel(got, *m):
			logModelAdded(in, s, "direct")
			writeJSON(w, http.StatusCreated, modelView(got))
			return false
		case gerr == nil && derived && got.Annotations[operationKey] != in.Operation: // another writer took the name: the next name
			c.dropSecret(created, in)
			return true
		case gerr == nil: // another Model of this name, or this operation with other settings: keep the Secret, it is listed
			writeErr(w, http.StatusConflict, "a model named "+in.Name+" already exists; choose another name")
			return false
		case apierrors.IsNotFound(gerr):
			c.dropSecret(created, in)
		default:
			slog.Error("add model: could not check whether the model exists; the key Secret is kept", "model", in.Name, "operation", in.Operation, "err", gerr)
		}
		if apierrors.IsAlreadyExists(err) {
			writeErr(w, http.StatusConflict, "a model named "+in.Name+" already exists; choose another name")
		} else {
			apiErrRedacted(w, err, keys...)
		}
		return false
	}
	logModelAdded(in, s, "direct")
	writeJSON(w, http.StatusCreated, modelView(*m))
	return false
}

// apiErrRedacted is apiErr for a request that carries a key: the message is cleaned before it is shown.
func apiErrRedacted(w http.ResponseWriter, err error, keys ...string) {
	key := func(msg string) string { return redact(msg, keys...) }
	switch {
	case apierrors.IsInvalid(err) || apierrors.IsBadRequest(err):
		writeErr(w, http.StatusBadRequest, key(strings.TrimSpace(err.Error())))
	case apierrors.IsForbidden(err):
		writeErr(w, http.StatusForbidden, "the console is not allowed to do that in Kubernetes: "+key(err.Error()))
	default:
		slog.Error("model key", "err", key(err.Error()))
		writeErr(w, http.StatusInternalServerError, "the console could not reach Kubernetes; try again")
	}
}

func logModelAdded(in ModelAddInput, s Session, mode string) {
	secret := in.SecretName
	if in.Credentials == "entered" {
		secret = llmSecretPrefix + in.Name
	}
	slog.Info("model added", "model", in.Name, "provider", in.Provider, "modelID", in.Model, "baseURL", apprecord.HideUserInfo(in.BaseURL), "credentials", in.Credentials,
		"credentialsRef", secret, "mode", mode, "by", s.Email)
}

// sameModel compares what an addition sets. Price and display name are left out: an admin may set them afterwards.
func sameModel(have, want v1.Model) bool {
	have.Spec.Price, want.Spec.Price, have.Spec.DisplayName, want.Spec.DisplayName = nil, nil, "", ""
	return reflect.DeepEqual(have.Spec, want.Spec)
}

// validateModelOffline runs the checks of `ambit validate` on the Model, as the pull request would be checked.
func validateModelOffline(ctx context.Context, m *v1.Model) ([]string, error) {
	manifest, err := Manifest("Model", m.Name, nil, m.Annotations, m.Spec)
	if err != nil {
		return nil, err
	}
	v, err := validator()
	if err != nil {
		return nil, err
	}
	obj, err := validate.Decode(manifest)
	if err != nil {
		return nil, err
	}
	return v.Object(ctx, obj)
}

func modelView(m v1.Model) ModelView {
	return ModelView{Name: m.Name, DisplayName: m.Spec.DisplayName, Model: m.Spec.Model, Provider: m.Spec.Provider,
		AllowedGroups: nonNil(m.Status.AllowedGroups), AllowedUsers: nonNil(m.Status.AllowedUsers), Ready: "Unknown", Price: m.Spec.Price,
		BaseURL: apprecord.HideUserInfo(m.Spec.BaseURL), AdditionalBaseURLs: sanitizedAdditionalBaseURLs(m)}
}

// sanitizedAdditionalBaseURLs returns the non-empty base URLs of the model's additional endpoints, with credentials hidden.
func sanitizedAdditionalBaseURLs(m v1.Model) []string {
	var out []string
	for _, e := range m.Spec.AdditionalEndpoints {
		if e.BaseURL != "" {
			out = append(out, apprecord.HideUserInfo(e.BaseURL))
		}
	}
	return out
}

// dropSecret deletes the Secret this request created, and only that exact one (UID precondition).
func (c *Catalog) dropSecret(sec *corev1.Secret, in ModelAddInput) {
	if sec == nil {
		return
	}
	c.removeKeySecret(sec, sec.UID, in)
}

// dropOwnSecret removes the key Secret of this operation after a pull request of another operation won the model's name,
// whether this request made the Secret or an earlier try of the same operation did. It keeps the Secret when the model of the
// winning pull request names it (the winner chose "Use an existing Secret"): that model needs it once it is merged.
func (c *Catalog) dropOwnSecret(ctx context.Context, in ModelAddInput, winner PullRequest) {
	if in.Credentials != "entered" {
		return
	}
	sec, err := c.secretMeta(ctx, llmSecretPrefix+in.Name)
	if err != nil || sec.Annotations[operationKey] != in.Operation {
		return // gone, or not this operation's Secret
	}
	if c.GitOps != nil && winner.Branch != "" {
		raw, found, err := c.GitOps.Repo.ReadFile(ctx, winner.Branch, c.GitOps.ObjectPath("models", in.Name))
		if err != nil || !found || strings.Contains(string(raw), "name: "+sec.Name) {
			// Unreadable or not there: keep the Secret, it is listed under Keys without a model.
			slog.Warn("add model: the key secret is kept, because the pull request that won the name may use it", "secret", sec.Name, "pull_request", winner.Number, "err", err)
			return
		}
	}
	c.removeKeySecret(sec, sec.UID, in)
}

// removeKeySecret deletes a key Secret with a UID precondition, unless a Model uses it.
func (c *Catalog) removeKeySecret(sec client.Object, uid types.UID, in ModelAddInput) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), 10*time.Second)
	defer cancel()
	// Another writer may have picked this Secret as the credentials of a Model that it made first: that Model needs it.
	if m, err := c.modelUsing(ctx, sec.GetName()); err != nil {
		slog.Error("add model: the key secret was not removed, because the models could not be read; it is listed under Keys without a model", "secret", sec.GetName(), "operation", in.Operation, "err", redact(err.Error(), in.ModelKeys.secrets()...))
		return
	} else if m != "" {
		return
	}
	// A Secret that this request made (it holds its key) is read once more and deleted only if it is still that version: a key
	// that an admin changed in the meantime is not deleted, and so is never put back as the older key.
	pre := client.Preconditions{UID: &uid}
	var held *corev1.Secret
	if s, ok := sec.(*corev1.Secret); ok && len(s.Data) > 0 {
		var cur corev1.Secret
		if err := c.Client.Get(ctx, client.ObjectKeyFromObject(s), &cur); err != nil {
			if !apierrors.IsNotFound(err) {
				slog.Error("add model: the key secret was not removed; it is listed under Keys without a model", "secret", s.Name, "operation", in.Operation, "err", redact(err.Error(), in.ModelKeys.secrets()...))
			}
			return
		}
		if cur.UID != uid {
			return // not the Secret this request made
		}
		held, sec = &cur, &cur
		pre.ResourceVersion = &cur.ResourceVersion
	}
	if err := c.Client.Delete(ctx, sec, pre); err != nil {
		if !apierrors.IsNotFound(err) {
			slog.Error("add model: the key secret was not removed (it changed, or the delete failed); it is listed under Keys without a model", "secret", sec.GetName(), "operation", in.Operation, "err", redact(err.Error(), in.ModelKeys.secrets()...))
		}
		return
	}
	// A Model that names the Secret can be stored between the read above and the delete. Read again: that Model needs its key.
	if m, err := c.modelUsing(ctx, sec.GetName()); err != nil || m == "" {
		return
	} else if held != nil {
		back := held.DeepCopy()
		back.UID, back.ResourceVersion, back.CreationTimestamp = "", "", metav1.Time{}
		if err := c.Client.Create(ctx, back); err != nil {
			slog.Error("add model: the key secret was removed while model "+m+" started to use it, and could not be put back; add the key again under Keys", "secret", sec.GetName(), "model", m, "err", redact(err.Error(), in.ModelKeys.secrets()...))
		} else {
			slog.Warn("add model: model "+m+" started to use the key secret while it was removed; it was put back", "secret", sec.GetName(), "model", m)
		}
	} else {
		slog.Error("add model: the key secret was removed while model "+m+" started to use it; add the key again under Keys", "secret", sec.GetName(), "model", m)
	}
}

// openModelPRs lists the open console pull requests that add a Model of this name.
func (c *Catalog) openModelPRs(ctx context.Context, in ModelAddInput) ([]PullRequest, error) {
	prs, err := c.GitOps.Repo.OpenPullRequests(ctx)
	if err != nil {
		return nil, err
	}
	head := branchPrefix + "add-model-" + in.Name + "-"
	var out []PullRequest
	for _, pr := range prs {
		if rest, ok := strings.CutPrefix(pr.Branch, head); ok && branchOpRE.MatchString(rest) {
			out = append(out, pr)
		}
	}
	return out, nil
}

// ensureModelSecret creates Secret ambit-llm-<name>. It never overwrites: a Secret that is not this operation's
// is refused (409). created is nil when the same operation already made it (a retry).
func (c *Catalog) ensureModelSecret(ctx context.Context, s Session, in ModelAddInput) (created *corev1.Secret, status int, err error) {
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: llmSecretPrefix + in.Name, Namespace: c.Namespace,
		Labels:      map[string]string{"app.kubernetes.io/managed-by": "ambit-console", modelSecretLabel: in.Name},
		Annotations: map[string]string{createdByKey: s.Email, operationKey: in.Operation, branchKey: modelBranch(in), modelInputKey: in.storedInput()}},
		Type: corev1.SecretTypeOpaque, Data: map[string][]byte{}}
	entries, err := in.ModelKeys.entries(in.Provider)
	if err != nil { // check() ran first; this is only a guard
		return nil, http.StatusBadRequest, err
	}
	for k, v := range entries {
		sec.Data[k] = []byte(v)
	}
	err = c.Client.Create(ctx, sec)
	if err == nil {
		return sec, 0, nil
	}
	exists := apierrors.IsAlreadyExists(err)
	if !exists {
		slog.Error("add model: create key secret", "secret", sec.Name, "operation", in.Operation, "err", redact(err.Error(), in.ModelKeys.secrets()...))
	}
	// An error that is not AlreadyExists may hide a Secret that was stored (timeout, canceled request): look at it.
	var cur corev1.Secret
	gctx, gcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer gcancel()
	if gerr := c.Client.Get(gctx, client.ObjectKeyFromObject(sec), &cur); gerr != nil {
		slog.Error("add model: read key secret", "secret", sec.Name, "operation", in.Operation, "err", redact(gerr.Error(), in.ModelKeys.secrets()...))
		return nil, http.StatusBadGateway, fmt.Errorf("could not store the key in Secret %s", sec.Name)
	}
	// The same operation, same input, same key. The comparison stays inside this process.
	mine := cur.Annotations[operationKey] == in.Operation && cur.Annotations[modelInputKey] == in.storedInput() &&
		sameData(cur.Data, sec.Data)
	switch {
	case mine && !exists:
		return &cur, 0, nil // stored after all: this request owns it, so it removes it if the Model fails
	case mine:
		return nil, 0, nil // a retry
	case !exists:
		return nil, http.StatusBadGateway, fmt.Errorf("could not store the key in Secret %s", sec.Name)
	}
	return nil, http.StatusConflict, fmt.Errorf("a Secret named %s already exists; choose Use an existing Secret, or another name", sec.Name)
}

// sameData compares two Secret data maps in constant time per entry. The comparison stays inside this process.
func sameData(a, b map[string][]byte) bool {
	same := len(a) == len(b)
	for k, v := range b {
		if subtle.ConstantTimeCompare(a[k], v) != 1 {
			same = false
		}
	}
	return same
}

// proposeModel opens the pull request with the Model manifest only. The key is not in it. created is the key Secret that
// this request made: it is removed when the repository already has the model's file (a retry cannot help). It returns true,
// having written nothing, when the name is taken (another open pull request added it first, or the repository has its file)
// and the name was derived: the caller tries the next name.
func (c *Catalog) proposeModel(w http.ResponseWriter, r *http.Request, s Session, in ModelAddInput, m *v1.Model, created *corev1.Secret, derived bool) bool {
	ctx := r.Context()
	manifest, err := Manifest("Model", m.Name, nil, m.Annotations, m.Spec)
	if err != nil {
		serverErr(w, err)
		return false
	}
	objs := []ProposedObject{{Kind: "Model", Plural: "models", Name: m.Name, Manifest: manifest}}
	title := "Ambit: add model " + in.Name
	branch := modelBranch(in)
	sec, _ := c.secretMeta(ctx, llmSecretPrefix+in.Name)
	if sec != nil && sec.Annotations[operationKey] == in.Operation && sec.Annotations[branchKey] != "" {
		branch = sec.Annotations[branchKey] // a closed pull request moved the operation to a new branch
	}
	pr, err := c.GitOps.ProposeObjects(ctx, branch, title, s.Email, objs)
	if errors.Is(err, ErrPullRequestClosed) {
		branch = fmt.Sprintf("%s-r%d", modelBranch(in), time.Now().UnixNano())
		if sec != nil && sec.Annotations[operationKey] == in.Operation {
			orig := sec.DeepCopy()
			sec.Annotations[branchKey] = branch
			err = c.Client.Patch(ctx, sec, client.MergeFrom(orig))
		} else {
			err = nil
		}
		if err == nil {
			pr, err = c.GitOps.ProposeObjects(ctx, branch, title, s.Email, objs)
		}
	}
	if err == nil {
		// Another operation can open a pull request for this name in the same moment: the older pull request stays.
		head := branchPrefix + "add-model-" + in.Name + "-"
		err = c.GitOps.dropIfNotFirst(ctx, pr, func(b string) bool {
			rest, ok := strings.CutPrefix(b, head)
			return ok && branchOpRE.MatchString(rest)
		})
	}
	if errors.Is(err, ErrNameRace) {
		var race nameRace
		errors.As(err, &race)
		c.dropOwnSecret(ctx, in, race.Winner)
		if derived {
			return true
		}
		writeErr(w, http.StatusConflict, "another pull request already adds a model named "+in.Name+"; choose another name")
		return false
	}
	var invalid *InvalidChange
	if errors.As(err, &invalid) {
		writeErr(w, http.StatusBadRequest, redact(invalid.Error(), in.ModelKeys.secrets()...))
		return false
	}
	if errors.Is(err, ErrAlreadyInRepo) {
		c.dropSecret(created, in)
		if derived {
			return true // the person did not choose this name: the next one is tried
		}
		writeErr(w, http.StatusConflict, inRepoAddMessage(c.GitOps.Repository, in.Name, "choose another name"))
		return false
	}
	if err != nil {
		slog.Error("add model: pull request", "model", in.Name, "operation", in.Operation, "err", redact(err.Error(), in.ModelKeys.secrets()...))
		writeErr(w, http.StatusBadGateway, "could not open the pull request in "+c.GitOps.Repository+"; retry, or remove the key under Keys without a model")
		return false
	}
	logModelAdded(in, s, "gitops")
	writeJSON(w, http.StatusAccepted, Proposed{PullRequest: pr})
	return false
}

// secretMeta reads a Secret's metadata only: labels and annotations, never its data.
func (c *Catalog) secretMeta(ctx context.Context, name string) (*metav1.PartialObjectMetadata, error) {
	sec := &metav1.PartialObjectMetadata{}
	sec.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
	if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, sec); err != nil {
		return nil, err
	}
	return sec, nil
}

// secretNames answers GET /api/model-secrets: the names of Secrets ambit-llm-*, from metadata only.
func (c *Catalog) secretNames(w http.ResponseWriter, r *http.Request, _ Session) {
	var l metav1.PartialObjectMetadataList
	l.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("SecretList"))
	if err := c.Client.List(r.Context(), &l, client.InNamespace(c.Namespace)); err != nil {
		serverErr(w, err)
		return
	}
	out := []string{}
	for _, it := range l.Items {
		if strings.HasPrefix(it.Name, llmSecretPrefix) {
			out = append(out, it.Name)
		}
	}
	slices.Sort(out)
	writeJSON(w, http.StatusOK, out)
}

// unfinishedModels lists key Secrets the console made whose Model is absent; nothing is removed automatically.
// An operation whose request is still running in this console is skipped; any other Secret without its Model is
// listed at once, so a request that died after the Secret was written does not stay hidden.
func (c *Catalog) unfinishedModels(w http.ResponseWriter, r *http.Request, _ Session) {
	ctx := r.Context()
	var secs metav1.PartialObjectMetadataList
	secs.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("SecretList"))
	if err := c.Client.List(ctx, &secs, client.InNamespace(c.Namespace), client.HasLabels{modelSecretLabel}); err != nil {
		serverErr(w, err)
		return
	}
	out := []UnfinishedModel{}
	for _, sec := range secs.Items {
		op, name := sec.Annotations[operationKey], sec.Labels[modelSecretLabel]
		if _, running := c.modelOps.Load(op); op == "" || running {
			continue
		}
		var m v1.Model
		err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &m)
		if err == nil && m.Annotations[operationKey] == op {
			continue // complete
		}
		if err != nil && !apierrors.IsNotFound(err) {
			serverErr(w, err)
			return
		}
		u := UnfinishedModel{Secret: sec.Name, Model: name, Operation: op, Deleted: err != nil && sec.Annotations[deleteBranchKey] != ""}
		if c.GitOps != nil && !u.Deleted {
			// ponytail: one GitHub lookup per addition not yet in the cluster, on every listing.
			st, found, err := c.GitOps.Repo.PullRequestByBranch(ctx, sec.Annotations[branchKey])
			if err != nil {
				c.pullRequestStateFailed(w, err)
				return
			}
			if found && !st.Closed {
				continue // open, or merged and waiting for the sync
			}
			if found {
				u.PullRequest = &st
			}
		}
		out = append(out, u)
	}
	writeJSON(w, http.StatusOK, out)
}

// pullRequestStateFailed answers a failed Git host call without its text; the detail goes to the log.
func (c *Catalog) pullRequestStateFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	slog.Error("model keys: pull request state", "err", err)
	writeErr(w, http.StatusBadGateway, "could not read pull request state from "+c.GitOps.Repository)
}

// removeModelKey deletes one Secret, only if the console made it for an addition that did not finish and no Model uses it.
func (c *Catalog) removeModelKey(w http.ResponseWriter, r *http.Request, s Session) {
	ctx := r.Context()
	sec, err := c.secretMeta(ctx, r.PathValue("secret"))
	if apierrors.IsNotFound(err) {
		writeErr(w, http.StatusNotFound, "no Secret named "+r.PathValue("secret"))
		return
	} else if err != nil {
		serverErr(w, err)
		return
	}
	if sec.Labels[modelSecretLabel] == "" || sec.Annotations[operationKey] == "" || sec.Labels["app.kubernetes.io/managed-by"] != "ambit-console" {
		writeErr(w, http.StatusConflict, "the console did not create this Secret for a model; it will not remove it")
		return
	}
	if m, err := c.modelUsing(ctx, sec.Name); err != nil {
		serverErr(w, err)
		return
	} else if m != "" {
		writeErr(w, http.StatusConflict, "the model "+m+" uses this Secret")
		return
	}
	// A Secret whose model a console pull request deleted: the add pull request was merged long ago; no Model uses
	// it (checked above), so it is removed without looking at that pull request.
	if c.GitOps != nil && sec.Annotations[branchKey] != "" && sec.Annotations[deleteBranchKey] == "" {
		st, found, err := c.GitOps.Repo.PullRequestByBranch(ctx, sec.Annotations[branchKey])
		if err != nil {
			c.pullRequestStateFailed(w, err)
			return
		}
		if found && !st.Closed {
			writeErr(w, http.StatusConflict, "its pull request is open or merged; close it first")
			return
		}
		if err := c.GitOps.Repo.DeleteBranch(ctx, sec.Annotations[branchKey]); err != nil {
			slog.Error("model keys: delete branch", "branch", sec.Annotations[branchKey], "err", err)
			writeErr(w, http.StatusBadGateway, "could not delete the branch of the pull request in "+c.GitOps.Repository)
			return
		}
	}
	if err := c.Client.Delete(ctx, sec, client.Preconditions{UID: ptrUID(sec.UID)}); err != nil && !apierrors.IsNotFound(err) {
		slog.Error("model keys: delete secret", "secret", sec.Name, "err", err)
		writeErr(w, http.StatusBadGateway, "could not remove the Secret "+sec.Name+"; see the console log")
		return
	}
	// A Model may have started to use the Secret between the check and the delete. Say so; do not hide it.
	m, err := c.modelUsing(ctx, sec.Name)
	if err != nil {
		slog.Warn("model key removed; the check for a model that uses it could not run", "secret", sec.Name, "by", s.Email, "err", err)
		writeErr(w, http.StatusBadGateway, "the Secret "+sec.Name+" was removed, but the re-check for a model that uses it could not run; check the models")
		return
	}
	if m != "" {
		slog.Warn("model key removed while a model started to use it", "secret", sec.Name, "model", m, "by", s.Email)
		writeErr(w, http.StatusConflict, "the Secret "+sec.Name+" was removed while the model "+m+" started using it; create the Secret again")
		return
	}
	slog.Info("model key removed", "secret", sec.Name, "by", s.Email)
	w.WriteHeader(http.StatusNoContent)
}

// modelUsing returns the name of a Model whose credentialsRef, or an additional endpoint's, names the Secret, or "".
func (c *Catalog) modelUsing(ctx context.Context, secret string) (string, error) {
	var ms v1.ModelList
	if err := c.Client.List(ctx, &ms, client.InNamespace(c.Namespace)); err != nil {
		return "", err
	}
	for _, m := range ms.Items {
		if m.Spec.CredentialsRef != nil && m.Spec.CredentialsRef.Name == secret {
			return m.Name, nil
		}
		for _, e := range m.Spec.AdditionalEndpoints {
			if e.CredentialsRef != nil && e.CredentialsRef.Name == secret {
				return m.Name, nil
			}
		}
	}
	return "", nil
}
