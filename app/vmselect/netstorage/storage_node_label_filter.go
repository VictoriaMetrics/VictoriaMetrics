package netstorage

import (
	"fmt"
	"slices"
	"strings"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/netutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/querytracer"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/regexutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
)

func getStorageNodesForTagFilterss(qt *querytracer.Tracer, tfss [][]storage.TagFilter) []*storageNode {
	snb := getStorageNodesBucket()
	if !snb.hasLabelFilters || len(tfss) == 0 {
		return snb.sns
	}
	tfmss := newTagFilterMatchers(tfss)
	sns := make([]*storageNode, 0, len(snb.sns))
	for _, sn := range snb.sns {
		if sn.labelFilter.mayMatchFilterss(tfmss) {
			sns = append(sns, sn)
			continue
		}
		qt.Printf("skip vmstorage %s, since its -storageNode.labelFilter cannot match the query", sn.connPool.Addr())
	}
	return sns
}

type storageNodeLabelFilter map[string][]string

// mustParseStorageNodeLabelFilters returns -storageNode.labelFilter values keyed by the corresponding -storageNode addrs.
func mustParseStorageNodeLabelFilters(addrs, labelFilters []string) map[string]storageNodeLabelFilter {
	if len(labelFilters) == 0 {
		return nil
	}
	if len(labelFilters) != len(addrs) {
		logger.Fatalf("the number of -storageNode.labelFilter args must match the number of -storageNode args; got %d vs %d", len(labelFilters), len(addrs))
	}
	snlfs := make(map[string]storageNodeLabelFilter, len(addrs))
	for i, addr := range addrs {
		if isStorageNodeDiscoveryAddr(addr) {
			logger.Fatalf("-storageNode.labelFilter cannot be used with automatic vmstorage discovery -storageNode=%q", addr)
		}
		key := normalizeStorageNodeAddr(addr)
		if _, ok := snlfs[key]; ok {
			logger.Fatalf("duplicate -storageNode=%q cannot be used with -storageNode.labelFilter", addr)
		}
		s := labelFilters[i]
		snlf, err := parseStorageNodeLabelFilter(s)
		if err != nil {
			logger.Fatalf("cannot parse -storageNode.labelFilter=%q for -storageNode=%q: %s", s, addr, err)
		}
		snlfs[key] = snlf
	}
	return snlfs
}

func isStorageNodeDiscoveryAddr(addr string) bool {
	_, addr = netutil.ParseGroupAddr(addr)
	return strings.HasPrefix(addr, "srv+") || strings.HasPrefix(addr, "file:")
}

// normalizeStorageNodeAddr adds the default port to addr, so -storageNode=host and host:8401 have the same key.
func normalizeStorageNodeAddr(addr string) string {
	groupName, hostPort := netutil.ParseGroupAddr(addr)
	normalizedAddr, err := netutil.NormalizeAddr(hostPort, 8401)
	if err != nil {
		// newStorageNode reports the invalid addr
		return addr
	}
	if groupName == "" {
		return normalizedAddr
	}
	return groupName + "/" + normalizedAddr
}

func parseStorageNodeLabelFilter(s string) (storageNodeLabelFilter, error) {
	if s == "" {
		return nil, nil
	}
	snlf := make(storageNodeLabelFilter)
	for pair := range strings.SplitSeq(s, "^^") {
		name, value, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, fmt.Errorf("missing `=` between label name and value in %q", pair)
		}
		if name == "" {
			return nil, fmt.Errorf("label name cannot be empty in %q", pair)
		}
		if name == "__name__" || isTenancyLabel(name) {
			return nil, fmt.Errorf("label name cannot be `%s` in %q", name, pair)
		}
		if value == "" {
			return nil, fmt.Errorf("label value cannot be empty in %q", pair)
		}
		snlf[name] = append(snlf[name], value)
	}
	return snlf, nil
}

func (snlf storageNodeLabelFilter) mayMatchFilterss(tfmss [][]tagFilterMatcher) bool {
	return slices.ContainsFunc(tfmss, snlf.mayMatchFilters)
}

func (snlf storageNodeLabelFilter) mayMatchFilters(tfms []tagFilterMatcher) bool {
	for i := range tfms {
		tfm := &tfms[i]
		values, ok := snlf[string(tfm.tf.Key)]
		if ok && !slices.ContainsFunc(values, tfm.match) {
			return false
		}
	}
	return true
}

type tagFilterMatcher struct {
	tf *storage.TagFilter

	// re is compiled from tf.Value on the first match and is reused for all storage nodes in the query.
	// It stays nil for non-regexp filters and for filters on labels, which aren't in the label filter.
	re *regexutil.PromRegex
}

func newTagFilterMatchers(tfss [][]storage.TagFilter) [][]tagFilterMatcher {
	tfmss := make([][]tagFilterMatcher, len(tfss))
	for i, tfs := range tfss {
		tfms := make([]tagFilterMatcher, len(tfs))
		for j := range tfs {
			tfms[j].tf = &tfs[j]
		}
		tfmss[i] = tfms
	}
	return tfmss
}

func (tfm *tagFilterMatcher) match(v string) bool {
	tf := tfm.tf
	if !tf.IsRegexp {
		return (v == string(tf.Value)) != tf.IsNegative
	}
	if tfm.re == nil {
		re, err := regexutil.NewPromRegex(string(tf.Value))
		if err != nil {
			// let the storage node return the error
			return true
		}
		tfm.re = re
	}
	return tfm.re.MatchString(v) != tf.IsNegative
}
