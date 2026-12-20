package console

import (
	"bufio"
	"context"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func TestValkeyACLFile(t *testing.T) {
	const password = "abc123"
	want := "user default on #6ca13d52ca70c883e0f0bb101e425a89e8624de51db2d2392593af6a84118090 ~* &* +@all\n"
	if got := valkeyACLFile(password); got != want {
		t.Fatalf("users.acl for %q:\ngot  %q\nwant %q", password, got, want)
	}
}

// The password goes into REDIS_AUTH as default:<password>, which ratelimit splits at the first colon, and into
// Kubernetes env expansion and a shell helper: only letters and digits.
func TestEnsureValkeyPasswordAlphabet(t *testing.T) {
	kube := fake.NewClientset()
	allowed := regexp.MustCompile(`^[A-Za-z0-9]{40}$`)
	for i := range 100 {
		pw, err := EnsureValkeyPassword(t.Context(), kube, testNS)
		if err != nil {
			t.Fatal(err)
		}
		if !allowed.MatchString(pw) {
			t.Fatalf("password %d is %q: want 40 characters from [A-Za-z0-9], with no colon or space", i, pw)
		}
		sec, err := kube.CoreV1().Secrets(testNS).Get(t.Context(), "ambit-valkey", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if string(sec.Data["password"]) != pw || string(sec.Data["users.acl"]) != valkeyACLFile(pw) {
			t.Fatalf("ambit-valkey keys: password %q acl %q for %q", sec.Data["password"], sec.Data["users.acl"], pw)
		}
		if err := kube.CoreV1().Secrets(testNS).Delete(t.Context(), "ambit-valkey", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

// The console sends AUTH default <password> for the bundled Valkey (Username set), and AUTH <password> for an
// external Valkey (Username empty, unchanged).
func TestValkeyAuthCommand(t *testing.T) {
	for _, tc := range []struct {
		name, username, password string
		want                     []string
	}{
		{"bundled", "default", "s3cret", []string{"AUTH", "default", "s3cret"}},
		{"external", "", "s3cret", []string{"AUTH", "s3cret"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			cmds := make(chan [][]string, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				r := bufio.NewReader(c)
				var got [][]string
				for len(got) < 2 {
					v, err := respRead(r)
					if err != nil {
						return
					}
					raw := v.([]any)
					args := make([]string, len(raw))
					for i, a := range raw {
						args[i] = a.(string)
					}
					got = append(got, args)
					switch args[0] {
					case "AUTH":
						if _, err := c.Write([]byte("+OK\r\n")); err != nil {
							return
						}
					case "GET":
						if _, err := c.Write([]byte("$1\r\n0\r\n")); err != nil {
							return
						}
					default:
						return
					}
				}
				cmds <- got
			}()
			vk := Valkey{Addr: ln.Addr().String(), Username: tc.username, Password: tc.password}
			got, err := vk.do(context.Background(), "GET", "key")
			if err != nil {
				t.Fatal(err)
			}
			if got != "0" {
				t.Fatalf("GET: got %v, want 0", got)
			}
			select {
			case c := <-cmds:
				if !slices.Equal(c[0], tc.want) {
					t.Fatalf("AUTH command: got %q, want %q", c[0], tc.want)
				}
				if !slices.Equal(c[1], []string{"GET", "key"}) {
					t.Fatalf("next command: got %q, want GET key", c[1])
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the fake Valkey server saw no commands")
			}
		})
	}
}

// Envtest: the console makes Secret ambit-valkey once; two replicas that start together end with one Secret and
// the same password; an existing Secret is returned as it is and never changed.
func TestEnsureValkeyPasswordEnvtest(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	}()
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	const ns = "ambit-valkey-envtest"
	if _, err := kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	// Two replicas start together.
	type result struct {
		pw  string
		err error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			pw, err := EnsureValkeyPassword(ctx, kube, ns)
			results <- result{pw, err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	var pws []string
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		pws = append(pws, r.pw)
	}
	if len(pws) != 2 || pws[0] != pws[1] || !regexp.MustCompile(`^[A-Za-z0-9]{40}$`).MatchString(pws[0]) {
		t.Fatalf("two replicas got %q", pws)
	}
	sec, err := kube.CoreV1().Secrets(ns).Get(ctx, "ambit-valkey", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(sec.Data["password"]) != pws[0] || string(sec.Data["users.acl"]) != valkeyACLFile(pws[0]) {
		t.Fatalf("ambit-valkey has wrong data: %q %q", sec.Data["password"], sec.Data["users.acl"])
	}

	// A later start sees the same Secret and does not change it.
	rv := sec.ResourceVersion
	pw, err := EnsureValkeyPassword(ctx, kube, ns)
	if err != nil {
		t.Fatal(err)
	}
	if pw != pws[0] {
		t.Fatalf("a later start got %q, want %q", pw, pws[0])
	}
	sec, err = kube.CoreV1().Secrets(ns).Get(ctx, "ambit-valkey", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sec.ResourceVersion != rv || string(sec.Data["users.acl"]) != valkeyACLFile(pws[0]) {
		t.Fatalf("an existing Secret changed: resourceVersion %s -> %s", rv, sec.ResourceVersion)
	}

	// A matching Secret with another key is returned as it is; the console never puts its keys in it again.
	sec.Data["marker"] = []byte("keep")
	sec, err = kube.CoreV1().Secrets(ns).Update(ctx, sec, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rv = sec.ResourceVersion
	pw, err = EnsureValkeyPassword(ctx, kube, ns)
	if err != nil {
		t.Fatal(err)
	}
	if pw != pws[0] {
		t.Fatalf("an existing Secret gave %q, want %q", pw, pws[0])
	}
	sec, err = kube.CoreV1().Secrets(ns).Get(ctx, "ambit-valkey", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sec.ResourceVersion != rv || string(sec.Data["users.acl"]) != valkeyACLFile(pws[0]) || string(sec.Data["marker"]) != "keep" {
		t.Fatalf("an existing Secret with another key changed: resourceVersion %s -> %s, data %q", rv, sec.ResourceVersion, sec.Data)
	}

	// A Secret whose users.acl is empty, nopass or another password is refused and left as it is.
	for i, bad := range []string{"", "user default on nopass ~* &* +@all\n", valkeyACLFile("AnotherPassword0123456789abcdefghij")} {
		sec.Data["users.acl"] = []byte(bad)
		sec.Data["marker"] = []byte("keep")
		sec, err = kube.CoreV1().Secrets(ns).Update(ctx, sec, metav1.UpdateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		rv = sec.ResourceVersion
		_, err = EnsureValkeyPassword(ctx, kube, ns)
		if err == nil || !strings.Contains(err.Error(), "users.acl") || !strings.Contains(err.Error(), "password") {
			t.Fatalf("ACL case %d: got error %v, want a refusal that names users.acl and password", i, err)
		}
		sec, err = kube.CoreV1().Secrets(ns).Get(ctx, "ambit-valkey", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if sec.ResourceVersion != rv || string(sec.Data["users.acl"]) != bad || string(sec.Data["marker"]) != "keep" {
			t.Fatalf("ACL case %d: the refused Secret changed: resourceVersion %s -> %s, data %q", i, rv, sec.ResourceVersion, sec.Data)
		}
	}
	list, err := kube.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{FieldSelector: "metadata.name=ambit-valkey"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("found %d Secrets ambit-valkey, want 1", len(list.Items))
	}
}

// With the fake client: a password outside the generated alphabet or shorter than 32 is refused, and the Secret is unchanged.
func TestEnsureValkeyPasswordRefusesInvalidPassword(t *testing.T) {
	kube := fake.NewClientset()
	for i, bad := range []string{"", "short", strings.Repeat("a", 31), strings.Repeat("a", 40) + ":"} {
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-valkey", Namespace: testNS},
			Data: map[string][]byte{"password": []byte(bad), "users.acl": []byte("keep")}}
		if _, err := kube.CoreV1().Secrets(testNS).Create(t.Context(), sec, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		_, err := EnsureValkeyPassword(t.Context(), kube, testNS)
		if err == nil || !strings.Contains(err.Error(), "password must be at least 32") {
			t.Fatalf("password case %d: got error %v, want a refusal for key password", i, err)
		}
		got, err := kube.CoreV1().Secrets(testNS).Get(t.Context(), "ambit-valkey", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if string(got.Data["password"]) != bad || string(got.Data["users.acl"]) != "keep" {
			t.Fatalf("password case %d: the refused Secret changed: %q", i, got.Data)
		}
		if err := kube.CoreV1().Secrets(testNS).Delete(t.Context(), "ambit-valkey", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

// With the fake client: an existing Secret whose users.acl is empty, nopass or another password is refused and unchanged.
func TestEnsureValkeyPasswordRefusesMismatchedACL(t *testing.T) {
	const pw = "Abcdefghijklmnopqrstuvwxyz0123456789ABCD"
	if !regexp.MustCompile(`^[A-Za-z0-9]{32,}$`).MatchString(pw) {
		t.Fatal("test password must match the generated form")
	}
	kube := fake.NewClientset()
	for i, bad := range []string{"", "user default on nopass ~* &* +@all\n", valkeyACLFile("AnotherPassword0123456789abcdefghij")} {
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-valkey", Namespace: testNS},
			Data: map[string][]byte{"password": []byte(pw), "users.acl": []byte(bad), "marker": []byte("keep")}}
		if _, err := kube.CoreV1().Secrets(testNS).Create(t.Context(), sec, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		_, err := EnsureValkeyPassword(t.Context(), kube, testNS)
		if err == nil || !strings.Contains(err.Error(), "users.acl") || !strings.Contains(err.Error(), "password") {
			t.Fatalf("ACL case %d: got error %v, want a refusal that names users.acl and password", i, err)
		}
		got, err := kube.CoreV1().Secrets(testNS).Get(t.Context(), "ambit-valkey", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if string(got.Data["users.acl"]) != bad || string(got.Data["marker"]) != "keep" {
			t.Fatalf("ACL case %d: the refused Secret changed: %q", i, got.Data)
		}
		if err := kube.CoreV1().Secrets(testNS).Delete(t.Context(), "ambit-valkey", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}
