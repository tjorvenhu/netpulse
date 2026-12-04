package publicapi

import (
	"net/http"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/auth"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/sse"
)

// Tags of the data routes in the OpenAPI document.
const (
	tagPlatform  = "Platform"
	tagGlobe     = "Globe"
	tagData      = "Measurements"
	tagIncidents = "Incidents"
	tagRegistry  = "Countries and networks"
	tagTargets   = "Targets"
	tagRouting   = "Routing"
)

// exploreAnonLimit is the extra budget of GET /measurements for callers
// without an API key: a sixth of the general anonymous budget, at least 5
// requests per minute. A key is bounded by its own limit only.
func exploreAnonLimit(anonPerMin int) func(r *http.Request) (string, int) {
	limit := max(anonPerMin/6, 5)
	return func(r *http.Request) (string, int) {
		if k, ok := auth.APIKeyFrom(r.Context()); ok {
			return "key:" + k.ID.String(), k.RateLimitPerMin
		}
		return "ip:" + httpx.RateKey(r), limit
	}
}

// mount registers the data routes. All are anonymous GETs. A request that
// carries an API key needs the scope "read" ("explore" for /measurements) and
// is counted against the limit of the key instead of the client address.
func (a *API) mount(rt *httpx.Router) {
	perClient := httpx.RateLimit(a.limiter, "public", time.Minute, auth.PublicRateKey(a.d.Options.AnonRatePerMin))
	data := rt.With(requireScope(auth.KeyScopeRead), perClient)
	explore := rt.With(requireScope(auth.KeyScopeExplore), perClient,
		httpx.RateLimit(a.limiter, "explore", time.Minute, exploreAnonLimit(a.d.Options.AnonRatePerMin)))

	get := func(path string, ttl time.Duration, params []string, build buildFunc, doc httpx.Doc) {
		doc.Query = params
		data.Get(path, a.cached(ttl, params, build), doc)
	}

	get("/meta", 60*time.Second, nil, a.siteMeta, httpx.Doc{Summary: "Site metadata: brand, URLs, agent release, attributions", Tag: tagPlatform, Response: contract.SiteMeta{}})
	get("/status", 5*time.Second, nil, a.status, httpx.Doc{Summary: "State of the platform and of the observed Internet", Tag: tagPlatform, Response: Status{}})
	get("/overview", 10*time.Second, nil, a.overview, httpx.Doc{Summary: "Overview: states, platform statistics, open incidents, routing events", Tag: tagPlatform, Response: contract.Overview{}})
	get("/coverage", 60*time.Second, nil, a.coverage, httpx.Doc{Summary: "Coverage of the measurement network with its gaps", Tag: tagPlatform, Response: contract.CoverageReport{}, Needs: "Coverage"})
	data.Get("/openapi.json", a.openAPI, httpx.Doc{Summary: "OpenAPI document of the public and the admin API", Tag: tagPlatform, Produces: "application/json"})

	get("/globe", 15*time.Second, []string{"layers"}, a.globe, httpx.Doc{Summary: "Globe data by layer: node cells, anchors, incidents, links, facilities, countries, BGP", Tag: tagGlobe, Response: contract.GlobeData{}})
	get("/probes", 30*time.Second, nil, a.probes, httpx.Doc{Summary: "Measurement nodes aggregated into grid cells", Tag: tagGlobe, Response: []contract.ProbeCell{}})
	get("/anchors", 60*time.Second, nil, a.anchors, httpx.Doc{Summary: "Platform anchors at city precision", Tag: tagGlobe, Response: []contract.GlobePoint{}})
	get("/replay", 60*time.Second, []string{"at"}, a.replay, httpx.Doc{Summary: "Globe data and platform statistics as of a past time", Tag: tagGlobe, Response: Replay{}})
	data.Get("/stream", a.d.Broker.Handler(sse.HandlerOptions{}), httpx.Doc{Summary: "Live events: stats, cell_activity, incident, routing, heartbeat", Tag: tagGlobe,
		Query: []string{"events"}, Produces: "text/event-stream"})

	get("/timeseries/{metric}", 30*time.Second, timeseriesParams, a.timeseries, httpx.Doc{Summary: "Time series of availability, latency, loss, measurements, nodes or dns_latency", Tag: tagData, Response: contract.TimeseriesResponse{}})
	get("/latency-matrix", 60*time.Second, matrixParams, a.latencyMatrix, httpx.Doc{Summary: "Latency between regions: nodes of one continent to targets in another", Tag: tagData, Response: LatencyMatrix{}})
	explore.Get("/measurements", a.measurements, httpx.Doc{Summary: "Explore: aggregated measurements grouped by whitelisted dimensions, as JSON or CSV", Tag: tagData,
		Query: exploreParams, Sort: exploreSortValues, SortDefault: "-measurements", Response: ExploreResult{}})

	get("/incidents", 15*time.Second, incidentListParams, a.incidentList, httpx.Doc{Summary: "Public incidents", Tag: tagIncidents,
		Sort: incidentSorts.Values(), SortDefault: incidentSorts.Default, Response: []contract.IncidentSummary{}})
	get("/incidents/{id}", 15*time.Second, nil, a.incidentDetail, httpx.Doc{Summary: "One public incident by ID or public ID", Tag: tagIncidents, Response: contract.IncidentDetail{}})
	data.Get("/incidents.rss", a.incidentRSS, httpx.Doc{Summary: "Public incidents as RSS feed", Tag: tagIncidents, Produces: "application/rss+xml"})

	get("/countries", 30*time.Second, nil, a.countries, httpx.Doc{Summary: "Countries with nodes or measurements", Tag: tagRegistry, Response: []contract.CountrySummary{}})
	get("/countries/{code}", 30*time.Second, nil, a.countryDetail, httpx.Doc{Summary: "One country: regions, providers, DNS, incidents", Tag: tagRegistry, Response: contract.CountryDetail{}})
	get("/networks", 30*time.Second, networkListParams, a.networks, httpx.Doc{Summary: "Networks (autonomous systems), searchable", Tag: tagRegistry,
		Sort: networkSortDoc.Values(), SortDefault: networkSortDoc.Default, Response: []contract.NetworkSummary{}})
	get("/networks/{asn}", 30*time.Second, nil, a.networkDetail, httpx.Doc{Summary: "One network: IP versions, routing events, incidents", Tag: tagRegistry, Response: contract.NetworkDetail{}})
	get("/ixps", 60*time.Second, ixpListParams, a.ixpList, httpx.Doc{Summary: "Internet exchange points of the registry with observations", Tag: tagRegistry,
		Sort: ixpSorts.Values(), SortDefault: ixpSorts.Default, Response: []RegistryEntity{}})
	get("/ixps/{slug}", 60*time.Second, nil, a.ixpDetail, httpx.Doc{Summary: "One Internet exchange point with observations", Tag: tagRegistry, Response: RegistryEntity{}})

	get("/dns", 30*time.Second, targetListParams, a.targetList(dnsListCategories), httpx.Doc{Summary: "DNS resolvers, root servers and TLD servers", Tag: tagTargets,
		Sort: targetSorts.Values(), SortDefault: targetSorts.Default, Response: []contract.TargetStats{}})
	get("/dns/{slug}", 30*time.Second, nil, a.targetDetail(dnsDetailCategories), httpx.Doc{Summary: "One DNS target", Tag: tagTargets, Response: contract.TargetDetail{}})
	get("/cloud", 30*time.Second, nil, a.cloud, httpx.Doc{Summary: "Cloud providers with their regions", Tag: tagTargets, Response: []CloudProvider{}})
	get("/services", 30*time.Second, targetListParams, a.targetList(serviceCategories), httpx.Doc{Summary: "Monitored services", Tag: tagTargets,
		Sort: targetSorts.Values(), SortDefault: targetSorts.Default, Response: []contract.TargetStats{}})
	get("/targets/{slug}", 30*time.Second, nil, a.targetDetail(nil), httpx.Doc{Summary: "One public target", Tag: tagTargets, Response: contract.TargetDetail{}})

	get("/routing/events", 15*time.Second, routingEventParams, a.routingList, httpx.Doc{Summary: "Notable routing events", Tag: tagRouting, Response: []contract.RoutingEventSummary{}})
	get("/routing/stats", 30*time.Second, routingStatsParams, a.routingStats, httpx.Doc{Summary: "Announcements and withdrawals per minute", Tag: tagRouting, Response: contract.TimeseriesResponse{}})
}
