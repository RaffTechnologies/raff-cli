package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	raff "github.com/rafftechnologies/raff-go"
	"github.com/rafftechnologies/raff-go/spec"
	"github.com/spf13/cobra"

	"github.com/rafftechnologies/raff-cli/internal/output"
)

// loadBalancerWait is how long --wait waits.
const loadBalancerWait = 45 * time.Minute

func newLoadBalancerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "load-balancer",
		Aliases: []string{"lb"},
		Short:   "Manage load balancers",
		Long: `Manage load balancers. A load balancer takes visitors on one public address and shares
them between servers of one VPC, picked one by one or by tag. Its size says how many connections it
holds open at once, and a backup gateway takes over when the first one stops. An HTTPS port gets a
free certificate for each of your domains.`,
	}
	cmd.AddCommand(newLoadBalancerListCmd())
	cmd.AddCommand(newLoadBalancerGetCmd())
	cmd.AddCommand(newLoadBalancerCreateCmd())
	cmd.AddCommand(newLoadBalancerUpdateCmd())
	cmd.AddCommand(newLoadBalancerServersCmd("add-server", "Send visitors to more servers"))
	cmd.AddCommand(newLoadBalancerServersCmd("remove-server", "Stop sending visitors to servers"))
	cmd.AddCommand(newLoadBalancerDomainsCmd("add-domain", "Get a free certificate for more domains"))
	cmd.AddCommand(newLoadBalancerDomainsCmd("remove-domain", "Remove domains and their certificates"))
	cmd.AddCommand(newLoadBalancerChangeIPCmd())
	cmd.AddCommand(newLoadBalancerDeleteCmd())
	return cmd
}

func newLoadBalancerListCmd() *cobra.Command {
	var vpcID string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List load balancers in every project you can see",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			opts := &raff.LoadBalancerListOptions{}
			if vpcID != "" {
				id, err := parseID("--vpc", vpcID)
				if err != nil {
					return err
				}
				opts.VpcID = &id
			}
			lbs, _, err := c.LoadBalancers.List(context.Background(), opts)
			if err != nil {
				return err
			}
			if outputFormat() == output.FormatJSON {
				data, _ := json.Marshal(lbs)
				output.PrintJSON(data)
				return nil
			}
			t := output.NewTable("ID", "NAME", "STATUS", "ADDRESS", "PORTS", "SERVERS UP", "SIZE", "VPC", "REGION")
			for i := range lbs {
				lb := &lbs[i]
				t.AddRow(lb.ID.String(), lb.Name, lb.Status, orDash(lb.PublicIP), loadBalancerPorts(lb.Listeners),
					loadBalancerServersUp(lb), loadBalancerSizeName(lb.Size, lb.HaEnabled), raff.StringValue(lb.VpcName), lb.Region)
			}
			t.Flush()
			return nil
		},
	}
	cmd.Flags().StringVar(&vpcID, "vpc", "", "Only the load balancers of this VPC (ID)")
	return cmd
}

func newLoadBalancerGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <load-balancer-id>",
		Short: "Show a load balancer, its ports, its certificates and the state of its servers",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			lb, _, err := c.LoadBalancers.Get(context.Background(), args[0])
			if err != nil {
				return err
			}
			return printLoadBalancer(lb)
		},
	}
}

func newLoadBalancerCreateCmd() *cobra.Command {
	var (
		name, vpcID, tagID, standby string
		newVPC, newVPCCidr, size    string
		region, ipID                string
		servers, domains            []string
		ha, connect, wait           bool
		ports                       loadBalancerPortFlags
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a load balancer (billed once it runs)",
		Long: `Create a load balancer in a VPC. Billing starts when it runs; see the sizes and prices with
` + "`raff pricing load-balancer`" + `. Size and backup gateway can be changed later.

--new-vpc creates a VPC with it and puts the servers in, while they run. In a VPC you have,
--connect-servers does the same for servers that are outside it.

A port is the visitors' port, or the visitors' port and the servers' port: --port 443:8443.
It passes everything on as TCP. Add /https for a free certificate, or /http: --port 443/https.
Balance, health check, proxy protocol and allowed addresses go on every --port of the command.
For ports with different settings, create with one and add the next with ` + "`raff load-balancer update`" + `,
or give them all in a file with --listeners-file. Rules by domain or path go in the file too.

An https port needs your domains, each with --domain. Point them at the address with an A record once
it runs; ` + "`raff load-balancer get`" + ` shows how far each certificate is. Your servers get plain HTTP on
port 80, or on the port you give: --port 443:8080/https. Port 80 opens by itself and sends visitors
to HTTPS. If you open it yourself, write 80/http: the free certificate needs it.

It gets a new address, or a free one you have reserved with --ip. When a server has the address you
want, create it with a new one, test it, then use ` + "`raff load-balancer change-ip`" + `.`,
		Example: `  raff load-balancer create --name shop-lb --vpc <vpc-id> --port 443/https \
    --domain example.com --domain www.example.com --server <server-id> --server <server-id> --wait
  raff load-balancer create --name shop-lb --vpc <vpc-id> --port 80 --port 443 \
    --server <server-id> --server <server-id> --wait
  raff load-balancer create --name api-lb --vpc <vpc-id> --port 443:8443 --tag <tag-id>
  raff load-balancer create --name shop-lb --new-vpc shop --size medium --ha --port 443 \
    --server <server-id> --server <server-id> --wait`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			req := &raff.CreateLoadBalancerRequest{Name: name}
			if newVPC != "" {
				req.NewVpc = &raff.LoadBalancerNewVPC{Name: newVPC}
				if newVPCCidr != "" {
					req.NewVpc.Cidr = raff.String(newVPCCidr)
				}
				if p := resolveProjectID(); p != "" {
					project, err := parseID("--project-id", p)
					if err != nil {
						return err
					}
					req.NewVpc.ProjectID = &project
				}
			} else {
				vpc, err := parseID("--vpc", vpcID)
				if err != nil {
					return err
				}
				if newVPCCidr != "" {
					return fmt.Errorf("--new-vpc-cidr goes with --new-vpc")
				}
				req.VpcID = &vpc
			}
			var err error
			if req.Size, err = loadBalancerSize(size); err != nil {
				return err
			}
			if region != "" {
				req.Region = raff.String(region)
			}
			if ipID != "" {
				ip, err := parseID("--ip", ipID)
				if err != nil {
					return err
				}
				req.IPID = &ip
			}
			if ha {
				req.HaEnabled = raff.Bool(true)
			}
			if connect {
				req.ConnectServers = raff.Bool(true)
			}
			listeners, err := ports.listeners(cmd, nil)
			if err != nil {
				return err
			}
			if len(listeners) == 0 {
				return fmt.Errorf("give at least one --port")
			}
			req.Listeners = listeners
			if len(domains) > 0 {
				req.Domains = &domains
			}
			if req.Targets, err = loadBalancerTargets(servers, tagID); err != nil {
				return err
			}
			if standby != "" {
				if req.Targets == nil {
					return fmt.Errorf("--standby-region goes with --server or --tag")
				}
				req.Targets.StandbyRegion = raff.String(standby)
			}
			c, err := newClient()
			if err != nil {
				return err
			}
			lb, _, err := c.LoadBalancers.Create(context.Background(), req)
			if err != nil {
				return err
			}
			return finishLoadBalancer(c, lb, wait)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Name (required)")
	cmd.Flags().StringVar(&vpcID, "vpc", "", "VPC of the servers (ID; this or --new-vpc)")
	cmd.Flags().StringVar(&newVPC, "new-vpc", "", "Create a VPC with this name and put the servers in (instead of --vpc)")
	cmd.Flags().StringVar(&newVPCCidr, "new-vpc-cidr", "", "Range of the new VPC, e.g. 10.20.0.0/24 (default a free one)")
	cmd.Flags().StringVar(&region, "region", "", "Where it runs, e.g. us-east or eu-central (default where most of its servers are)")
	cmd.Flags().StringVar(&ipID, "ip", "", "Start with this free reserved address (ID from `raff ip list`; default a new one)")
	cmd.Flags().StringVar(&size, "size", "", "small (default), medium or large")
	cmd.Flags().BoolVar(&ha, "ha", false, "Add a backup gateway that takes over when the first one stops")
	cmd.Flags().BoolVar(&connect, "connect-servers", false, "Put servers that are outside the VPC into it")
	cmd.Flags().StringVar(&standby, "standby-region", "", "Servers of this region get visitors only while no other server answers")
	cmd.Flags().StringArrayVar(&servers, "server", nil, "Server that gets visitors (ID, repeat for more)")
	cmd.Flags().StringVar(&tagID, "tag", "", "Every server with this tag gets visitors (ID, instead of --server)")
	cmd.Flags().StringSliceVar(&domains, "domain", nil, "Domain that gets a free certificate for the https ports (repeat for more)")
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until it runs")
	ports.add(cmd)
	_ = cmd.MarkFlagRequired("name")
	cmd.MarkFlagsOneRequired("vpc", "new-vpc")
	cmd.MarkFlagsMutuallyExclusive("vpc", "new-vpc")
	cmd.MarkFlagsMutuallyExclusive("server", "tag")
	return cmd
}

func newLoadBalancerUpdateCmd() *cobra.Command {
	var (
		name, tagID, standby, size, ha string
		servers, domains               []string
		connect, force, wait           bool
		ports                          loadBalancerPortFlags
	)
	cmd := &cobra.Command{
		Use:   "update <load-balancer-id>",
		Short: "Change the name, the ports, the domains, the servers, the size or the backup gateway",
		Long: `Change a load balancer. Its address stays.

--port gives the whole new list of ports: one you leave out is closed, and one that is there already
keeps its settings unless you change them with a flag. Without --port, the other port flags change
every port. --server gives the whole new list of servers, and --domain the whole new list of domains;
to add or remove some, use ` + "`raff load-balancer add-server`" + `, ` + "`remove-server`" + `, ` + "`add-domain`" + ` and
` + "`remove-domain`" + `.

To turn HTTPS on, write --port 443/https with your domains. A port 80 that is open as TCP must become
80/http in the same command, or be left out: the free certificate needs it. A TCP port you change to
https goes to port 80 on the servers unless you name another one, and one you change to tcp (443/tcp) loses its rules.

For --size and --ha a new gateway starts first and then takes over the address. A change that costs
more is confirmed first. If the load balancer was ordered as a subscription, the difference for the rest
of the period is paid at once, from the balance or the card; for a smaller one it goes back to the balance.`,
		Example: `  raff load-balancer update <id> --port 443/https --port 80/http --domain example.com
  raff load-balancer update <id> --port 80 --port 443
  raff load-balancer update <id> --check-path /health
  raff load-balancer update <id> --allow ""       # everyone may connect again
  raff load-balancer update <id> --size medium --ha on
  raff load-balancer update <id> --standby-region eu-central`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			set := cmd.Flags().Changed
			req := &raff.UpdateLoadBalancerRequest{}
			var err error
			if req.Size, err = loadBalancerSize(size); err != nil {
				return err
			}
			switch ha {
			case "":
			case "on", "off":
				req.HaEnabled = raff.Bool(ha == "on")
			default:
				return fmt.Errorf("--ha must be on or off")
			}
			if set("name") {
				req.Name = raff.String(name)
			}
			resize := req.Size != nil || req.HaEnabled != nil
			targets := set("server") || set("tag") || set("standby-region") || connect
			if req.Name == nil && !resize && !targets && !set("domain") && !ports.changed(cmd) {
				return fmt.Errorf("nothing to change: give --name, a port flag, --domain, --server, --tag, --standby-region, --size or --ha")
			}
			if set("domain") {
				names := slices.DeleteFunc(slices.Clone(domains), func(d string) bool { return strings.TrimSpace(d) == "" })
				if names == nil {
					names = []string{} // --domain "" removes them all
				}
				req.Domains = &names
			}
			c, err := newClient()
			if err != nil {
				return err
			}
			now, _, err := c.LoadBalancers.Get(context.Background(), args[0])
			if err != nil {
				return err
			}
			if targets {
				req.Targets = loadBalancerTargetsNow(now, connect)
				if set("server") || set("tag") {
					picked, err := loadBalancerTargets(servers, tagID)
					if err != nil {
						return err
					}
					if picked == nil {
						picked = &raff.LoadBalancerTargets{}
					}
					req.Targets.ServerIds, req.Targets.TagID = picked.ServerIds, picked.TagID
				}
				if set("standby-region") {
					req.Targets.StandbyRegion = raff.String(standby)
				}
				req.ConnectServers = loadBalancerConnect(now, req.Targets, connect)
			}
			if ports.changed(cmd) {
				listeners, err := ports.listeners(cmd, now.Listeners)
				if err != nil {
					return err
				}
				req.Listeners = &listeners
			}
			if resize && !force {
				ok, err := confirmLoadBalancerPrice(c, now, req)
				if err != nil {
					return err
				}
				if !ok {
					fmt.Println("Aborted.")
					return nil
				}
			}
			lb, _, err := c.LoadBalancers.Update(context.Background(), args[0], req)
			if err != nil {
				return err
			}
			return finishLoadBalancer(c, lb, wait)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "New name")
	cmd.Flags().StringArrayVar(&servers, "server", nil, "The servers that get visitors from now on (ID, repeat for more)")
	cmd.Flags().StringVar(&tagID, "tag", "", "Every server with this tag gets visitors from now on (ID)")
	cmd.Flags().StringSliceVar(&domains, "domain", nil, "The domains with a free certificate from now on (repeat for more; \"\" for none)")
	cmd.Flags().BoolVar(&connect, "connect-servers", false, "Put servers that are outside the VPC into it")
	cmd.Flags().StringVar(&standby, "standby-region", "", "Servers of this region get visitors only while no other server answers (\"\" for all in turn)")
	cmd.Flags().StringVar(&size, "size", "", "small, medium or large")
	cmd.Flags().StringVar(&ha, "ha", "", "Backup gateway: on or off")
	cmd.Flags().BoolVar(&force, "force", false, "Skip the question when it costs more")
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until the change runs")
	ports.add(cmd)
	cmd.MarkFlagsMutuallyExclusive("server", "tag")
	return cmd
}

func newLoadBalancerServersCmd(use, short string) *cobra.Command {
	var connect, wait bool
	cmd := &cobra.Command{
		Use:   use + " <load-balancer-id> <server-id>...",
		Short: short,
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			var picked []uuid.UUID
			for _, s := range args[1:] {
				id, err := parseID("server", s)
				if err != nil {
					return err
				}
				picked = append(picked, id)
			}
			now, _, err := c.LoadBalancers.Get(context.Background(), args[0])
			if err != nil {
				return err
			}
			targets, err := changedServers(now, picked, use == "add-server")
			if err != nil {
				return err
			}
			lb, _, err := c.LoadBalancers.Update(context.Background(), args[0],
				&raff.UpdateLoadBalancerRequest{Targets: targets, ConnectServers: loadBalancerConnect(now, targets, connect)})
			if err != nil {
				return err
			}
			return finishLoadBalancer(c, lb, wait)
		},
	}
	if use == "add-server" {
		cmd.Flags().BoolVar(&connect, "connect-servers", false, "Put servers that are outside the VPC into it")
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until the change runs")
	return cmd
}

func newLoadBalancerDomainsCmd(use, short string) *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   use + " <load-balancer-id> <domain>...",
		Short: short,
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			now, _, err := c.LoadBalancers.Get(context.Background(), args[0])
			if err != nil {
				return err
			}
			domains, err := changedDomains(now, args[1:], use == "add-domain")
			if err != nil {
				return err
			}
			lb, _, err := c.LoadBalancers.Update(context.Background(), args[0], &raff.UpdateLoadBalancerRequest{Domains: &domains})
			if err != nil {
				return err
			}
			return finishLoadBalancer(c, lb, wait)
		},
	}
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until the change runs (not for the certificate)")
	return cmd
}

// changedDomains are the domains after adding or removing the named ones.
func changedDomains(lb *raff.LoadBalancer, named []string, add bool) ([]string, error) {
	domains := []string{}
	if lb.Domains != nil {
		domains = slices.Clone(*lb.Domains)
	}
	for _, d := range named {
		d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
		i := slices.Index(domains, d)
		switch {
		case add && i < 0:
			domains = append(domains, d)
		case !add && i < 0:
			return nil, fmt.Errorf("%s does not have the domain %s", lb.Name, d)
		case !add:
			for _, l := range lb.Listeners {
				if listenerProtocol(l) == spec.LoadBalancerListenerProtocolHTTPS && slices.ContainsFunc(listenerRules(l), func(r raff.LoadBalancerRule) bool { return raff.StringValue(r.Domain) == d }) {
					return nil, fmt.Errorf("a rule of port %d uses %s: take it out first, with `raff load-balancer update --listeners-file`", l.Port, d)
				}
			}
			domains = slices.Delete(domains, i, i+1)
		}
	}
	return domains, nil
}

func newLoadBalancerChangeIPCmd() *cobra.Command {
	var ipID, serverGets string
	var force, wait bool
	cmd := &cobra.Command{
		Use:   "change-ip <load-balancer-id>",
		Short: "Give a load balancer another address, also the one of a server",
		Long: `Give a running load balancer another public IPv4 address of your account: a free reserved one, or
the one a server has now. Domains that point to that server then reach the load balancer, with no DNS change.

The server gets another public address, free, or none with --server-gets none (its VPC needs a Platform
Router). Connect to it with the new address from then on: at the old one only the ports of the load
balancer answer. Some visitors may wait up to 20 seconds while the address moves.

If the load balancer cannot reach your servers from the new address, nothing changes.`,
		Example: `  raff load-balancer change-ip <load-balancer-id> --ip <ip-id> --wait`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ip, err := parseID("--ip", ipID)
			if err != nil {
				return err
			}
			gets := spec.ChangeLoadBalancerIPRequestServerGets(strings.ReplaceAll(serverGets, "-", "_"))
			if !gets.Valid() {
				return fmt.Errorf("--server-gets is new-address or none")
			}
			req := &raff.ChangeLoadBalancerIPRequest{IPID: ip, ServerGets: &gets}
			c, err := newClient()
			if err != nil {
				return err
			}
			if !force {
				lb, _, err := c.LoadBalancers.Get(context.Background(), args[0])
				if err != nil {
					return err
				}
				next, _, err := c.IPs.Get(context.Background(), ipID)
				if err != nil {
					return err
				}
				fmt.Print(changeIPQuestion(lb, next, serverGets == "none"))
				var answer string
				fmt.Scanln(&answer)
				if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
					fmt.Println("Aborted.")
					return nil
				}
			}
			lb, _, err := c.LoadBalancers.ChangeIP(context.Background(), args[0], req)
			if err != nil {
				return err
			}
			if wait {
				fmt.Fprintf(os.Stderr, "The address of %s changes, waiting until it is done...\n", lb.Name)
				ctx, cancel := context.WithTimeout(context.Background(), loadBalancerWait)
				defer cancel()
				if lb, err = c.LoadBalancers.WaitForIP(ctx, args[0]); err != nil {
					return err
				}
			}
			return printLoadBalancer(lb)
		},
	}
	cmd.Flags().StringVar(&ipID, "ip", "", "The address it gets (ID from `raff ip list`, required)")
	cmd.Flags().StringVar(&serverGets, "server-gets", "new-address", "What a server that has the address gets: new-address or none")
	cmd.Flags().BoolVar(&force, "force", false, "Skip confirmation prompt")
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until it is done, the old connections too")
	_ = cmd.MarkFlagRequired("ip")
	return cmd
}

// changeIPQuestion says what stops before an address moves.
func changeIPQuestion(lb *raff.LoadBalancer, next *raff.FloatingIP, none bool) string {
	q := fmt.Sprintf("Give %s the address %s instead of %s?", lb.Name, next.IPAddress, orDash(lb.PublicIP))
	if next.Status == spec.FloatingIPStatusInUse {
		gets := "gets another address"
		if none {
			gets = "has no public address afterwards"
		}
		q += fmt.Sprintf(" The server that has %s %s, and some visitors may wait up to 20 seconds while it moves.", next.IPAddress, gets)
	}
	if lb.PublicIPReserved == nil || !*lb.PublicIPReserved {
		q += fmt.Sprintf(" %s does not come back.", orDash(lb.PublicIP))
	}
	return q + " [y/N]: "
}

func newLoadBalancerDeleteCmd() *cobra.Command {
	var force, wait bool
	cmd := &cobra.Command{
		Use:   "delete <load-balancer-id>",
		Short: "Delete a load balancer; its address does not come back unless you keep it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			if !force {
				lb, _, err := c.LoadBalancers.Get(context.Background(), args[0])
				if err != nil {
					return err
				}
				after := "does not come back"
				if lb.PublicIPReserved != nil && *lb.PublicIPReserved {
					after = "stays in your account"
				}
				fmt.Printf("Delete %s? Its address %s stops answering and %s. [y/N]: ", lb.Name, orDash(lb.PublicIP), after)
				var answer string
				fmt.Scanln(&answer)
				if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
					fmt.Println("Aborted.")
					return nil
				}
			}
			if _, err := c.LoadBalancers.Delete(context.Background(), args[0]); err != nil {
				return err
			}
			if !wait {
				return printActionMessage("Load balancer deletion started.")
			}
			ctx, cancel := context.WithTimeout(context.Background(), loadBalancerWait)
			defer cancel()
			if err := c.LoadBalancers.WaitForDeleted(ctx, args[0]); err != nil {
				return err
			}
			return printActionMessage("Load balancer deleted.")
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Skip confirmation prompt")
	cmd.Flags().BoolVar(&wait, "wait", false, "Wait until it is gone")
	return cmd
}

// loadBalancerPortFlags are the flags about ports, the same on create and update.
type loadBalancerPortFlags struct {
	ports, allow               []string
	file, balance, check, path string
	interval, fall, rise       int
	proxy, sticky              bool
}

var loadBalancerPortFlagNames = []string{"port", "listeners-file", "balance", "allow", "proxy-protocol", "sticky", "check", "check-path",
	"check-interval", "check-fall", "check-rise"}

func (f *loadBalancerPortFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringArrayVar(&f.ports, "port", nil, "Port to open, or visitors' port:servers' port, with /http or /https at the end if it is not TCP (repeat for more)")
	fl.StringVar(&f.file, "listeners-file", "", "Every port with its settings as a JSON list, as in the API (- reads from standard input)")
	fl.StringVar(&f.balance, "balance", "", "Who gets the next visitor: roundrobin (default) or leastconn")
	fl.StringSliceVar(&f.allow, "allow", nil, "IPv4 addresses or networks that may connect, comma separated (default everyone)")
	fl.BoolVar(&f.proxy, "proxy-protocol", false, "Tell the servers the visitor's address on TCP ports (PROXY protocol v2; turn it on in the servers first)")
	fl.BoolVar(&f.sticky, "sticky", false, "Keep a visitor on the same server, with a cookie (http and https ports)")
	fl.StringVar(&f.check, "check", "", "Health check: tcp (default) or http")
	fl.StringVar(&f.path, "check-path", "", "Path of an http check; sets --check http")
	fl.IntVar(&f.interval, "check-interval", 0, "Seconds between two checks, 2-300 (default 2)")
	fl.IntVar(&f.fall, "check-fall", 0, "Failed checks until a server gets no visitors, 1-10 (default 3)")
	fl.IntVar(&f.rise, "check-rise", 0, "Good checks until it gets visitors again, 1-10 (default 2)")
	for _, name := range loadBalancerPortFlagNames {
		if name != "listeners-file" {
			cmd.MarkFlagsMutuallyExclusive("listeners-file", name)
		}
	}
}

func (f *loadBalancerPortFlags) changed(cmd *cobra.Command) bool {
	return slices.ContainsFunc(loadBalancerPortFlagNames, cmd.Flags().Changed)
}

// listeners is the port list the flags ask for. now holds the ports there are: one that stays keeps what no flag
// changes, so that a change never opens a port to everyone by accident.
func (f *loadBalancerPortFlags) listeners(cmd *cobra.Command, now []raff.LoadBalancerListener) ([]raff.LoadBalancerListener, error) {
	if f.file != "" {
		return readListeners(f.file)
	}
	out := slices.Clone(now)
	if cmd.Flags().Changed("port") {
		out = nil
		for _, p := range f.ports {
			l, err := parseListenerPort(p)
			if err != nil {
				return nil, err
			}
			if i := slices.IndexFunc(now, func(n raff.LoadBalancerListener) bool { return n.Port == l.Port }); i >= 0 {
				kept := now[i]
				if l.Protocol != nil && *l.Protocol != listenerProtocol(kept) {
					const tcp, https = spec.LoadBalancerListenerProtocolTCP, spec.LoadBalancerListenerProtocolHTTPS
					if from := listenerProtocol(kept); from == tcp && *l.Protocol == https || from == https && *l.Protocol == tcp {
						kept.TargetPort = nil // it was for the other type: HTTPS was opened there, now they get plain HTTP
					}
					kept.Protocol = l.Protocol
					if *l.Protocol == spec.LoadBalancerListenerProtocolTCP {
						kept.Sticky, kept.Rules = nil, nil
					} else {
						kept.ProxyProtocol = nil // only TCP ports have it
					}
				}
				if l.TargetPort != nil {
					kept.TargetPort = l.TargetPort
				}
				l = kept
			}
			out = append(out, l)
		}
	}
	set := cmd.Flags().Changed
	tcp := func(l raff.LoadBalancerListener) bool {
		return listenerProtocol(l) == spec.LoadBalancerListenerProtocolTCP
	}
	if f.sticky && !slices.ContainsFunc(out, func(l raff.LoadBalancerListener) bool { return !tcp(l) }) {
		return nil, fmt.Errorf("--sticky needs a port with /http or /https")
	}
	for i := range out {
		l := &out[i]
		if set("sticky") && !tcp(*l) {
			l.Sticky = raff.Bool(f.sticky)
		}
		if set("balance") {
			b := spec.LoadBalancerListenerBalance(f.balance)
			l.Balance = &b
		}
		if set("allow") {
			allow := slices.DeleteFunc(slices.Clone(f.allow), func(a string) bool { return strings.TrimSpace(a) == "" })
			l.AllowedCidrs = &allow
		}
		if set("proxy-protocol") {
			l.ProxyProtocol = raff.Bool(f.proxy)
		}
		if !slices.ContainsFunc([]string{"check", "check-path", "check-interval", "check-fall", "check-rise"}, set) {
			continue
		}
		var h raff.LoadBalancerHealthCheck
		if l.HealthCheck != nil {
			h = *l.HealthCheck
		}
		if set("check-path") {
			t := spec.LoadBalancerHealthCheckTypeHTTP
			h.Type, h.Path = &t, raff.String(f.path)
		}
		if set("check") {
			t := spec.LoadBalancerHealthCheckType(f.check)
			h.Type = &t
			if t == spec.LoadBalancerHealthCheckTypeTCP && !set("check-path") {
				h.Path = nil // a TCP check has none
			}
		}
		if set("check-interval") {
			h.IntervalS = raff.Int(f.interval)
		}
		if set("check-fall") {
			h.Fall = raff.Int(f.fall)
		}
		if set("check-rise") {
			h.Rise = raff.Int(f.rise)
		}
		l.HealthCheck = &h
	}
	return out, nil
}

func readListeners(file string) ([]raff.LoadBalancerListener, error) {
	in := os.Stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	var out []raff.LoadBalancerListener
	dec := json.NewDecoder(in)
	dec.DisallowUnknownFields() // a misspelt allowed_cidrs would open the port to everyone
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("--listeners-file: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--listeners-file: it has no ports")
	}
	return out, nil
}

// parseListenerPort reads "443", "443:8443", "443/https" or "443:8080/https".
func parseListenerPort(v string) (raff.LoadBalancerListener, error) {
	var l raff.LoadBalancerListener
	numbers, kind, typed := strings.Cut(v, "/")
	if typed {
		p := spec.LoadBalancerListenerProtocol(strings.ToLower(kind))
		if !p.Valid() {
			return l, fmt.Errorf("--port %q: after the / comes tcp, http or https", v)
		}
		l.Protocol = &p
	}
	port, target, both := strings.Cut(numbers, ":")
	n, err := strconv.Atoi(port)
	if err == nil {
		l.Port = n
		if both {
			if n, err = strconv.Atoi(target); err == nil {
				l.TargetPort = raff.Int(n)
			}
		}
	}
	if err != nil {
		return l, fmt.Errorf("--port %q: write a port like 443, or visitors' port:servers' port like 443:8443", v)
	}
	return l, nil
}

// loadBalancerTargets is nil when nobody is named: the servers can come later.
func loadBalancerTargets(servers []string, tagID string) (*raff.LoadBalancerTargets, error) {
	if tagID != "" {
		id, err := parseID("--tag", tagID)
		if err != nil {
			return nil, err
		}
		return &raff.LoadBalancerTargets{TagID: raff.String(id.String())}, nil
	}
	if len(servers) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, 0, len(servers))
	for _, s := range servers {
		id, err := parseID("--server", s)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return &raff.LoadBalancerTargets{ServerIds: &ids}, nil
}

// loadBalancerSize is nil when none is given.
func loadBalancerSize(v string) (*raff.LoadBalancerSize, error) {
	if v == "" {
		return nil, nil
	}
	size := raff.LoadBalancerSize(v)
	if !size.Valid() {
		return nil, fmt.Errorf("--size must be small, medium or large")
	}
	return &size, nil
}

func loadBalancerSizeName(size raff.LoadBalancerSize, ha bool) string {
	if ha {
		return string(size) + " with a backup gateway"
	}
	return string(size)
}

// confirmLoadBalancerPrice asks when the new size costs more. A cheaper one needs no question.
func confirmLoadBalancerPrice(c *raff.Client, now *raff.LoadBalancer, req *raff.UpdateLoadBalancerRequest) (bool, error) {
	size, ha := now.Size, now.HaEnabled
	if req.Size != nil {
		size = *req.Size
	}
	if req.HaEnabled != nil {
		ha = *req.HaEnabled
	}
	if size == now.Size && ha == now.HaEnabled {
		return true, nil
	}
	plans, _, err := c.Pricing.ListLoadBalancer(context.Background())
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(plans, func(p raff.LoadBalancerPricing) bool { return p.Size == size && p.HaEnabled == ha })
	if i < 0 {
		return false, fmt.Errorf("there is no price for %s", loadBalancerSizeName(size, ha))
	}
	price := plans[i].MonthlyPrice
	if now.PricePerMonth != nil && price <= *now.PricePerMonth {
		return true, nil
	}
	paid := "It is billed by the hour."
	if now.BillingType == spec.LoadBalancerBillingTypeSubscription {
		paid = "The difference for the rest of the period is paid at once."
	}
	return confirm(fmt.Sprintf("Change %s to %s? It costs $%.2f a month from now on (now %s). %s",
		now.Name, loadBalancerSizeName(size, ha), price, amountOr(now.PricePerMonth, "$%.2f"), paid)), nil
}

// loadBalancerTargetsNow are the targets as they can be sent back. The API refuses a list that names a server that
// left the VPC, unless connect puts it back in.
func loadBalancerTargetsNow(lb *raff.LoadBalancer, connect bool) *raff.LoadBalancerTargets {
	t := &raff.LoadBalancerTargets{}
	if r := raff.StringValue(lb.Targets.StandbyRegion); r != "" {
		t.StandbyRegion = raff.String(r)
	}
	if tag := raff.StringValue(lb.Targets.TagID); tag != "" {
		t.TagID = raff.String(tag)
		return t
	}
	known := append(loadBalancerServers(lb), loadBalancerJoining(lb)...)
	ids := []uuid.UUID{}
	if lb.Targets.ServerIds != nil {
		for _, id := range *lb.Targets.ServerIds {
			if connect || slices.Contains(known, id) {
				ids = append(ids, id)
			}
		}
	}
	t.ServerIds = &ids
	return t
}

// loadBalancerConnect says connect_servers when it was asked for, and also when servers of an earlier change are
// still joining: without it the API would take them for strangers. It never lets another server in unasked.
func loadBalancerConnect(now *raff.LoadBalancer, t *raff.LoadBalancerTargets, asked bool) *bool {
	joining := loadBalancerJoining(now)
	if tag := raff.StringValue(t.TagID); tag != "" {
		asked = asked || len(joining) > 0 && tag == raff.StringValue(now.Targets.TagID)
	} else if t.ServerIds != nil && !asked {
		known := append(loadBalancerServers(now), joining...)
		asked = slices.ContainsFunc(*t.ServerIds, func(id uuid.UUID) bool { return slices.Contains(joining, id) }) &&
			!slices.ContainsFunc(*t.ServerIds, func(id uuid.UUID) bool { return !slices.Contains(known, id) })
	}
	if !asked {
		return nil
	}
	return raff.Bool(true)
}

// loadBalancerJoining are the servers that are still being put into the VPC.
func loadBalancerJoining(lb *raff.LoadBalancer) []uuid.UUID {
	if lb.ConnectingServerIds == nil {
		return nil
	}
	return *lb.ConnectingServerIds
}

// changedServers are the targets after adding or removing the picked servers.
func changedServers(lb *raff.LoadBalancer, picked []uuid.UUID, add bool) (*raff.LoadBalancerTargets, error) {
	if raff.StringValue(lb.Targets.TagID) != "" {
		return nil, fmt.Errorf("%s sends visitors to every server with a tag: add the tag to a server or remove it, or give a list with `raff load-balancer update --server`", lb.Name)
	}
	listed := []uuid.UUID{}
	if lb.Targets.ServerIds != nil {
		listed = *lb.Targets.ServerIds
	}
	targets := loadBalancerTargetsNow(lb, false)
	ids := *targets.ServerIds
	for _, p := range picked {
		switch {
		case add && !slices.Contains(ids, p):
			ids = append(ids, p)
		case !add && !slices.Contains(listed, p):
			return nil, fmt.Errorf("%s does not send visitors to server %s", lb.Name, p)
		case !add:
			ids = slices.DeleteFunc(ids, func(id uuid.UUID) bool { return id == p })
		}
	}
	targets.ServerIds = &ids
	return targets, nil
}

// loadBalancerServers are the servers it has a state for, each once.
func loadBalancerServers(lb *raff.LoadBalancer) []uuid.UUID {
	var ids []uuid.UUID
	if lb.TargetStates != nil {
		for _, s := range *lb.TargetStates {
			if s.ServerID != nil && !slices.Contains(ids, *s.ServerID) {
				ids = append(ids, *s.ServerID)
			}
		}
	}
	return ids
}

// loadBalancerServersUp is "1/2": the servers that get visitors on every port, of all.
func loadBalancerServersUp(lb *raff.LoadBalancer) string {
	all := loadBalancerServers(lb)
	bad := map[uuid.UUID]bool{}
	if lb.TargetStates != nil {
		for _, s := range *lb.TargetStates {
			if st := raff.StringValue(s.State); s.ServerID != nil && st != "up" && st != "unchecked" {
				bad[*s.ServerID] = true
			}
		}
	}
	return fmt.Sprintf("%d/%d", len(all)-len(bad), len(all))
}

func loadBalancerPorts(ls []raff.LoadBalancerListener) string {
	var out []string
	for _, l := range ls {
		p := strconv.Itoa(l.Port)
		if t := intValue(l.TargetPort); t != 0 && t != l.Port {
			p += ":" + strconv.Itoa(t)
		}
		if kind := listenerProtocol(l); kind != spec.LoadBalancerListenerProtocolTCP {
			p += "/" + string(kind)
		}
		out = append(out, p)
	}
	return strings.Join(out, ", ")
}

// finishLoadBalancer waits when asked to, then prints it.
func finishLoadBalancer(c *raff.Client, lb *raff.LoadBalancer, wait bool) error {
	if wait {
		fmt.Fprintf(os.Stderr, "Load balancer %s is %s, waiting until it runs...\n", lb.ID, lb.Status)
		ctx, cancel := context.WithTimeout(context.Background(), loadBalancerWait)
		defer cancel()
		ready, err := c.LoadBalancers.WaitForActive(ctx, lb.ID.String())
		if err != nil {
			return err
		}
		lb = ready
	}
	return printLoadBalancer(lb)
}

// loadBalancerAddress says that it is kept, and where it is going.
func loadBalancerAddress(lb *raff.LoadBalancer) string {
	a := orDash(lb.PublicIP)
	if lb.PublicIPReserved != nil && *lb.PublicIPReserved {
		a += " (reserved)"
	}
	if c := lb.AddressChange; c != nil {
		step := ""
		if c.Step != nil {
			step = string(*c.Step)
		}
		a = fmt.Sprintf("%s, changing from %s to %s: %s", a, raff.StringValue(c.OldAddress), raff.StringValue(c.Address), step)
		if e := raff.StringValue(lb.AddressError); e != "" {
			a += ". " + e
		}
		return a
	}
	if e := raff.StringValue(lb.AddressError); e != "" {
		a += ". The last change was given up: " + e
	}
	return a
}

func printLoadBalancer(lb *raff.LoadBalancer) error {
	if outputFormat() == output.FormatJSON {
		data, _ := json.Marshal(lb)
		output.PrintJSON(data)
		return nil
	}
	price := ""
	if lb.PricePerMonth != nil {
		price = fmt.Sprintf("$%.2f", *lb.PricePerMonth)
	}
	status := lb.Status
	if d := raff.StringValue(lb.StatusDetail); d != "" {
		status += ": " + d
	}
	gateways := 1
	if lb.HaEnabled {
		gateways = 2
	}
	pairs := [][2]string{
		{"ID", lb.ID.String()},
		{"Name", lb.Name},
		{"Status", status},
		{"Address", loadBalancerAddress(lb)},
		{"VPC", fmt.Sprintf("%s (%s)", raff.StringValue(lb.VpcName), lb.VpcID)},
		{"Region", lb.Region},
		{"Size", loadBalancerSizeName(lb.Size, lb.HaEnabled)},
		{"Gateways up", fmt.Sprintf("%d of %d", intValue(lb.GatewaysOnline), gateways)},
		{"Connections", fmt.Sprintf("%d of %d", intValue(lb.Connections), intValue(lb.MaxConnections))},
		{"Price / month", price},
		{"Billing type", string(lb.BillingType)},
		{"Created", createdAtString(lb.CreatedAt)},
	}
	if tag := raff.StringValue(lb.Targets.TagID); tag != "" {
		pairs = append(pairs, [2]string{"Servers by tag", tag})
	}
	if r := raff.StringValue(lb.Targets.StandbyRegion); r != "" {
		pairs = append(pairs, [2]string{"Standby region", r})
	}
	if ids := loadBalancerJoining(lb); len(ids) > 0 {
		var joining []string
		for _, id := range ids {
			joining = append(joining, id.String())
		}
		pairs = append(pairs, [2]string{"Joining the VPC", strings.Join(joining, ", ")})
	}
	output.PrintDetail(pairs)

	fmt.Println("\nPorts:")
	t := output.NewTable("PORT", "TYPE", "SERVER PORT", "BALANCE", "HEALTH CHECK", "PROXY PROTOCOL", "SAME SERVER", "WHO MAY CONNECT")
	rules := false
	for _, l := range lb.Listeners {
		t.AddRow(strconv.Itoa(l.Port), string(listenerProtocol(l)), strconv.Itoa(intValue(l.TargetPort)), listenerBalance(l), listenerCheck(l),
			onOff(l.ProxyProtocol), onOff(l.Sticky), listenerAllow(l))
		rules = rules || len(listenerRules(l)) > 0
	}
	t.Flush()

	if rules {
		fmt.Println("\nRules (the first that fits wins):")
		t = output.NewTable("PORT", "RULE", "DOMAIN", "PATH", "SERVER PORT", "SERVERS")
		for _, l := range lb.Listeners {
			for i, r := range listenerRules(l) {
				servers := "the load balancer's"
				if r.ServerIds != nil && len(*r.ServerIds) > 0 {
					var ids []string
					for _, id := range *r.ServerIds {
						ids = append(ids, id.String())
					}
					servers = strings.Join(ids, ", ")
				}
				t.AddRow(strconv.Itoa(l.Port), strconv.Itoa(i+1), orAny(r.Domain), orAny(r.Path), strconv.Itoa(intValue(r.TargetPort)), servers)
			}
		}
		t.Flush()
	}

	if lb.DomainStates != nil && len(*lb.DomainStates) > 0 {
		fmt.Println("\nDomains:")
		t = output.NewTable("DOMAIN", "CERTIFICATE", "UNTIL", "DETAIL")
		for _, d := range *lb.DomainStates {
			until := "-"
			if d.ExpiresAt != nil {
				until = d.ExpiresAt.UTC().Format(time.DateOnly)
			}
			t.AddRow(d.Domain, d.Status, until, raff.StringValue(d.Detail))
		}
		t.Flush()
	}

	fmt.Println("\nServers:")
	if len(loadBalancerServers(lb)) == 0 {
		fmt.Println("None. Visitors get no answer until you add one.")
		return nil
	}
	t = output.NewTable("SERVER ID", "NAME", "PRIVATE ADDRESS", "PORT", "SERVER PORT", "STATE", "REASON")
	for _, s := range *lb.TargetStates {
		id := ""
		if s.ServerID != nil {
			id = s.ServerID.String()
		}
		port := strconv.Itoa(intValue(s.Port))
		if n := intValue(s.Rule); n > 0 {
			port += " rule " + strconv.Itoa(n)
		}
		t.AddRow(id, raff.StringValue(s.Name), raff.StringValue(s.Address), port, strconv.Itoa(intValue(s.TargetPort)), raff.StringValue(s.State), raff.StringValue(s.Reason))
	}
	t.Flush()
	return nil
}

func listenerProtocol(l raff.LoadBalancerListener) spec.LoadBalancerListenerProtocol {
	if l.Protocol == nil || *l.Protocol == "" {
		return spec.LoadBalancerListenerProtocolTCP
	}
	return *l.Protocol
}

func listenerRules(l raff.LoadBalancerListener) []raff.LoadBalancerRule {
	if l.Rules == nil {
		return nil
	}
	return *l.Rules
}

func orAny(s *string) string {
	if v := raff.StringValue(s); v != "" {
		return v
	}
	return "any"
}

func listenerBalance(l raff.LoadBalancerListener) string {
	if l.Balance == nil {
		return string(spec.LoadBalancerListenerBalanceRoundrobin)
	}
	return string(*l.Balance)
}

func listenerCheck(l raff.LoadBalancerListener) string {
	h := l.HealthCheck
	if h == nil || h.Type == nil {
		return "tcp"
	}
	out := string(*h.Type)
	if p := raff.StringValue(h.Path); p != "" {
		out += " " + p
	}
	return fmt.Sprintf("%s, every %ds", out, intValue(h.IntervalS))
}

func listenerAllow(l raff.LoadBalancerListener) string {
	if l.AllowedCidrs == nil || len(*l.AllowedCidrs) == 0 {
		return "everyone"
	}
	return strings.Join(*l.AllowedCidrs, ", ")
}

func onOff(v *bool) string {
	if v != nil && *v {
		return "on"
	}
	return "off"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func parseID(what, v string) (uuid.UUID, error) {
	id, err := uuid.Parse(v)
	if err != nil {
		return id, fmt.Errorf("%s: %q is not an ID", what, v)
	}
	return id, nil
}
