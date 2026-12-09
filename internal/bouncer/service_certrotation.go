package bouncer

import (
	"fmt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/internal/certfp"
)

// BouncerServ "certfp status|stage|activate|discard": staged client
// certificate rotation. Importing a PEM needs the web admin or nubbectl:
// IRC lines are too short for one.

func certFPNetwork(ctx *serviceContext, params []string, extra func(fs flagSet)) (*network, error) {
	fs := newFlagSet()
	netName := fs.String("network", "", "select a network")
	if extra != nil {
		extra(fs)
	}
	if err := fs.Parse(params); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}
	return getNetworkFromFlag(ctx, *netName)
}

func printCertInfo(ctx *serviceContext, label string, info *adminapi.CertInfo) {
	if info == nil {
		ctx.print(label + ": none")
		return
	}
	expires := ""
	if !info.NotAfter.IsZero() {
		expires = fmt.Sprintf(", expires %s", info.NotAfter.Format("2006-01-02"))
	}
	ctx.print(fmt.Sprintf("%s: SHA-256 %s, SHA-512 %s%s", label, info.SHA256, info.SHA512, expires))
}

func handleServiceCertFPStatus(ctx *serviceContext, params []string) error {
	net, err := certFPNetwork(ctx, params, nil)
	if err != nil {
		return err
	}
	certs, err := ctx.adminService().NetworkCerts(ctx, ctx.user.Username, net.ID)
	if err != nil {
		return err
	}
	printCertInfo(ctx, "Active", certs.Active)
	printCertInfo(ctx, "Pending", certs.Pending)
	return nil
}

func handleServiceCertFPStage(ctx *serviceContext, params []string) error {
	var keyType *string
	var bits *int
	net, err := certFPNetwork(ctx, params, func(fs flagSet) {
		keyType = fs.String("key-type", "rsa", "")
		bits = fs.Int("bits", 3072, "")
	})
	if err != nil {
		return err
	}
	if *bits <= 0 || *bits > certfp.MaxRSABits {
		return fmt.Errorf("invalid value for -bits")
	}
	info, err := ctx.adminService().StageNetworkCert(ctx, ctx.user.Username, net.ID, *keyType, *bits)
	if err != nil {
		return err
	}
	printCertInfo(ctx, "Pending certificate generated", info)
	ctx.print("Register it with the network's services (for example /msg NickServ CERT ADD " + info.SHA512 + "), then run \"certfp activate\".")
	return nil
}

func handleServiceCertFPActivate(ctx *serviceContext, params []string) error {
	net, err := certFPNetwork(ctx, params, nil)
	if err != nil {
		return err
	}
	certs, err := ctx.adminService().ActivateNetworkCert(ctx, ctx.user.Username, net.ID)
	if err != nil {
		return err
	}
	printCertInfo(ctx, "Active", certs.Active)
	if certs.Pending != nil {
		printCertInfo(ctx, "Previous (pending, \"certfp activate\" rolls back)", certs.Pending)
	}
	ctx.print("SASL EXTERNAL uses the new certificate from the next connection to the network.")
	return nil
}

func handleServiceCertFPDiscard(ctx *serviceContext, params []string) error {
	net, err := certFPNetwork(ctx, params, nil)
	if err != nil {
		return err
	}
	if err := ctx.adminService().DiscardPendingNetworkCert(ctx, ctx.user.Username, net.ID); err != nil {
		return err
	}
	ctx.print("Pending certificate deleted.")
	return nil
}

// flagSet is the subset of *flag.FlagSet used to add flags.
type flagSet interface {
	String(name, value, usage string) *string
	Int(name string, value int, usage string) *int
}
