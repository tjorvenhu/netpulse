package routing

// tier1Source names where the lists below come from. They are deliberately
// short and only used by the low-confidence route leak heuristic.
const tier1Source = "Wikipedia, \"Tier 1 network\", revision of 2026-11-26, checked 2026-12-03"

// tier1ASNs are the networks listed as tier 1 (no transit provider) in
// https://en.wikipedia.org/wiki/Tier_1_network.
var tier1ASNs = map[uint32]bool{
	7018:  true, // AT&T
	3320:  true, // Deutsche Telekom Global Carrier
	3257:  true, // GTT Communications
	6830:  true, // Liberty Global
	3356:  true, // Lumen (Level 3)
	2914:  true, // NTT Communications
	5511:  true, // Orange
	3491:  true, // PCCW Global
	6453:  true, // Tata Communications
	6762:  true, // Telecom Italia Sparkle
	1299:  true, // Arelion
	12956: true, // Telxius
	701:   true, // Verizon
	6461:  true, // Zayo
}

// largeTransitASNs are the "other major networks" of the same article: large
// transit networks that buy some transit themselves. One of them between two
// tier 1 networks is ordinary, so the heuristic ignores them. The second
// group are sibling ASNs of tier 1 networks.
var largeTransitASNs = map[uint32]bool{
	4134:  true, // China Telecom
	23764: true, // China Telecom Global
	4837:  true, // China Unicom
	7473:  true, // Singtel
	174:   true, // Cogent
	6939:  true, // Hurricane Electric
	9002:  true, // RETN
	1273:  true, // Vodafone Carrier Services
	4637:  true, // Telstra
	7922:  true, // Comcast

	702:  true, // Verizon (Europe)
	703:  true, // Verizon (Asia Pacific)
	3549: true, // Lumen (Global Crossing)
}

// builtinSiblings are ASNs of one operator among the lists above, in the
// syntax of DetectorOptions.Siblings.
const builtinSiblings = "701+702+703,3356+3549,4134+23764"
