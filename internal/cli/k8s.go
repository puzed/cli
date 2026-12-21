package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/puzed/cli/internal/apiclient"
	"github.com/puzed/cli/internal/kubeconfig"
)

const pageSize = 100

func table(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
}

func str(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func dash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func (a *app) workersList(ctx context.Context, args []string) error {
	cmd := a.newCommand("workers ls", "puzed workers ls [--output json]", true)
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	workers := []apiclient.Worker{}
	cursor := ""
	for {
		page, err := s.client.ListWorkers(ctx, apiclient.ListWorkersParams{PageSize: pageSize, Cursor: cursor})
		if err != nil {
			return err
		}
		workers = append(workers, page.Items...)
		if cursor = str(page.NextCursor); cursor == "" {
			break
		}
	}
	if cmd.json() {
		return writeJSON(a.env.Stdout, workers)
	}
	w := table(a.env.Stdout)
	fmt.Fprintln(w, "NAME\tSTATUS\tVERSION\tARCH\tADDRESS")
	for _, worker := range workers {
		status := worker.Status
		if worker.Draining {
			status += " (draining)"
		}
		if worker.FaultState != "" && worker.FaultState != "ok" {
			status += " (" + worker.FaultState + ")"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", worker.Name, status, dash(worker.AgentVersion), dash(worker.Arch), dash(worker.Address))
	}
	return w.Flush()
}

func (a *app) listClusters(ctx context.Context, client *apiclient.Client) ([]apiclient.KubernetesCluster, error) {
	clusters := []apiclient.KubernetesCluster{}
	cursor := ""
	for {
		page, err := client.ListKubernetesClusters(ctx, apiclient.ListKubernetesClustersParams{PageSize: pageSize, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		clusters = append(clusters, page.Items...)
		if cursor = str(page.NextCursor); cursor == "" {
			return clusters, nil
		}
	}
}

func (a *app) clustersList(ctx context.Context, args []string) error {
	cmd := a.newCommand("k8s clusters ls", "puzed k8s clusters ls [--output json]", true)
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	clusters, err := a.listClusters(ctx, s.client)
	if err != nil {
		return err
	}
	if cmd.json() {
		return writeJSON(a.env.Stdout, clusters)
	}
	w := table(a.env.Stdout)
	fmt.Fprintln(w, "NAME\tSTATE\tVERSION\tNODES READY\tID")
	for _, cluster := range clusters {
		fmt.Fprintf(w, "%s\t%s\t%s\t%d/%d\t%s\n", cluster.Name, cluster.State, cluster.Version, cluster.ReadyNodeCount, cluster.NodeCount, cluster.ID)
	}
	return w.Flush()
}

// chooseCluster picks the cluster from --cluster, then PUZED_CLUSTER, then the org's only one.
func (a *app) chooseCluster(ctx context.Context, client *apiclient.Client, flagValue string) (apiclient.KubernetesCluster, error) {
	want := flagValue
	if want == "" {
		want = a.env.Getenv("PUZED_CLUSTER")
	}
	clusters, err := a.listClusters(ctx, client)
	if err != nil {
		return apiclient.KubernetesCluster{}, err
	}
	names := make([]string, 0, len(clusters))
	for _, cluster := range clusters {
		names = append(names, cluster.Name)
	}
	if want != "" {
		for _, cluster := range clusters {
			if cluster.ID == want || cluster.Name == want {
				return cluster, nil
			}
		}
		return apiclient.KubernetesCluster{}, fmt.Errorf("no Kubernetes cluster named %q (clusters: %s)", want, dash(strings.Join(names, ", ")))
	}
	switch len(clusters) {
	case 0:
		return apiclient.KubernetesCluster{}, errors.New("the org has no Kubernetes clusters")
	case 1:
		return clusters[0], nil
	}
	return apiclient.KubernetesCluster{}, usagef("the org has %d clusters; choose one with --cluster or PUZED_CLUSTER: %s", len(clusters), strings.Join(names, ", "))
}

func (a *app) nodesList(ctx context.Context, args []string) error {
	cmd := a.newCommand("k8s nodes ls", "puzed k8s nodes ls [--cluster C] [--output json]", true)
	var clusterFlag string
	cmd.fs.StringVar(&clusterFlag, "cluster", "", "cluster name or id (default: PUZED_CLUSTER, then the org's only cluster)")
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	cluster, err := a.chooseCluster(ctx, s.client, clusterFlag)
	if err != nil {
		return err
	}
	nodes, err := s.client.ListKubernetesNodes(ctx, cluster.ID)
	if err != nil {
		return err
	}
	items := nodes.Items
	if items == nil {
		items = []apiclient.KubernetesNode{}
	}
	if cmd.json() {
		return writeJSON(a.env.Stdout, items)
	}
	w := table(a.env.Stdout)
	fmt.Fprintln(w, "MACHINE\tNODE\tSTATE\tREADY\tVERSION\tSTEP")
	for _, node := range items {
		ready := "no"
		if node.Ready {
			ready = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", node.MachineName, dash(str(node.NodeName)), node.State, ready, node.Version, node.Step)
	}
	return w.Flush()
}

func (a *app) kubeconfig(ctx context.Context, args []string) error {
	cmd := a.newCommand("k8s kubeconfig", "puzed k8s kubeconfig [--cluster C] [--ttl 1h] [--direct] [--merge [--use-context]]", false)
	var (
		clusterFlag string
		ttl         time.Duration
		direct      bool
		merge       bool
		useContext  bool
	)
	cmd.fs.StringVar(&clusterFlag, "cluster", "", "cluster name or id (default: PUZED_CLUSTER, then the org's only cluster)")
	cmd.fs.DurationVar(&ttl, "ttl", 0, "lifetime of the kubeconfig's credential, 10m to 24h (default 1h)")
	cmd.fs.BoolVar(&direct, "direct", false, "reach the cluster's API server directly instead of through Puzed Platform")
	cmd.fs.BoolVar(&merge, "merge", false, "merge into $KUBECONFIG's first file or ~/.kube/config instead of printing")
	cmd.fs.BoolVar(&useContext, "use-context", false, "with --merge, make it the current context")
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	if useContext && !merge {
		return usagef("k8s kubeconfig: --use-context needs --merge")
	}
	if ttl < 0 || ttl%time.Second != 0 {
		return usagef("k8s kubeconfig: --ttl must be a positive whole number of seconds")
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	cluster, err := a.chooseCluster(ctx, s.client, clusterFlag)
	if err != nil {
		return err
	}
	request := apiclient.CreateKubeconfigRequest{}
	if ttl > 0 {
		seconds := int64(ttl / time.Second)
		request.TTLSeconds = &seconds
	}
	if direct {
		request.Direct = &direct
	}
	issued, err := s.client.CreateKubernetesKubeconfig(ctx, cluster.ID, request)
	var apiErr *apiclient.APIError
	if errors.As(err, &apiErr) && apiErr.Code == "kubeconfig_requires_https" {
		// kubectl never sends a token over plain http. puzed itself still works.
		return fmt.Errorf("%w\nkubectl will not send a token over http. From the cluster's network use --direct; otherwise serve Puzed Platform over https and run puzed login --url https://<address>", err)
	}
	if err != nil {
		return err
	}
	if !merge {
		_, err := io.WriteString(a.env.Stdout, issued.Kubeconfig)
		return err
	}
	path, err := kubeconfig.DefaultPath(a.env.Getenv)
	if err != nil {
		return err
	}
	result, err := kubeconfig.MergeFile(path, []byte(issued.Kubeconfig), useContext)
	if err != nil {
		return fmt.Errorf("merging into %s: %w", path, err)
	}
	fmt.Fprintf(a.env.Stdout, "Merged context %q (role %s, expires %s) into %s\n", issued.Context, issued.Role, issued.ExpiresAt, path)
	if result.CurrentContext == issued.Context {
		fmt.Fprintf(a.env.Stdout, "Current context is %q\n", issued.Context)
	} else {
		fmt.Fprintf(a.env.Stdout, "Use it with: kubectl --context %s get nodes\n", issued.Context)
	}
	return nil
}

func (a *app) rawAPI(ctx context.Context, args []string) error {
	cmd := a.newCommand("api", "puzed api <method> <path> [--data <json>|@file|-]\n\nA path not starting with /api/ or /install/ is taken as under /api/v1/.", false)
	var data string
	cmd.fs.StringVar(&data, "data", "", "request body: JSON text, @file, or - for standard input")
	positional, err := cmd.parse(args, 2)
	if err != nil {
		return err
	}
	if len(positional) != 2 {
		return usagef("usage: puzed api <method> <path> [--data D]")
	}
	method := strings.ToUpper(positional[0])
	path := positional[1]
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/install/") && path != "/openapi.json" {
		path = "/api/v1" + path
	}
	var body io.Reader
	contentType := ""
	switch {
	case data == "-":
		body, contentType = a.env.Stdin, "application/json"
	case strings.HasPrefix(data, "@"):
		file, err := os.Open(data[1:])
		if err != nil {
			return usagef("api: %v", err)
		}
		defer file.Close()
		body, contentType = file, "application/json"
	case data != "":
		body, contentType = strings.NewReader(data), "application/json"
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	resp, err := s.client.Request(ctx, method, path, nil, contentType, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return apiclient.ErrorFromResponse(resp)
	}
	_, err = io.Copy(a.env.Stdout, resp.Body)
	if err == nil && resp.StatusCode == http.StatusNoContent {
		fmt.Fprintln(a.env.Stderr, "204 No Content")
	}
	return err
}
