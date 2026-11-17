package nettest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

func isTimeout(err error) bool {
	var de *net.DNSError
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &de) && de.IsTimeout)
}

// Reverse DNS (PTR) of the address: free, system resolver. The name is shown and its pattern ("dynamic-1-2-3-4",
// "ec2-….compute.amazonaws.com") is a weak vote for the nature of the address. It scores nothing.
func queryRDNS(ctx context.Context, q repQuery) repOut {
	o := repOut{RepSource: RepSource{ID: "rdns", Name: i18n.Tr("反向解析"), URL: ""}}
	names, err := q.env.lookupAddr(ctx, q.ip.String())
	var de *net.DNSError
	switch {
	case err != nil && errors.As(err, &de) && de.IsNotFound, err == nil && len(names) == 0:
		o.Status = RepOK
		o.Detail = i18n.Tr("没有反向解析记录")
		return o
	case err != nil && len(names) == 0:
		failOut(&o, err)
		return o
	}
	ptr := strings.TrimSuffix(names[0], ".")
	o.Status = RepOK
	o.Net.RDNS = ptr
	o.Detail = ptr
	switch rdnsStyle(ptr) {
	case "idc":
		o.Votes = []repVote{{"idc", fmt.Sprintf(i18n.Tr("反向解析 %s 是服务器/云主机样式"), ptr), 0.5}}
	case "resi":
		o.Votes = []repVote{{"resi", fmt.Sprintf(i18n.Tr("反向解析 %s 是家庭宽带（动态/客户）样式"), ptr), 1}}
	}
	return o
}
