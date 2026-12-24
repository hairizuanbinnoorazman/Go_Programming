package main

// A shortlist or saved personal preference is research material. Standalone
// curated branches need an explicit review of both halal scope and public access.
func publicCuratedRestaurant(row Row) bool {
	if !publicCatalogueOutlet(row) || row["halal_eligible"] != true || row["public_access"] != true {
		return false
	}
	for _, field := range []string{"halal_evidence", "public_access_evidence"} {
		if _, err := safeURL(str(row, field)); err != nil {
			return false
		}
	}
	return str(row, "address") != ""
}

// Project source evidence onto active branch identities without changing the
// original observations in storage. Reviewed aliases resolve to their canonical
// public branch; evidence belonging only to excluded premises stays internal.
func publicCatalogueEvidence(outlets, menus, ratings, curated []Row) ([]Row, []Row) {
	canonical := map[string]string{}
	active := map[string]Row{}
	byName, byBrand := map[string][]Row{}, map[string][]Row{}
	for _, outlet := range outlets {
		key := str(outlet, "key")
		active[key] = outlet
		canonical[key] = key
		for _, alias := range asStrings(outlet["alias_outlet_keys"]) {
			canonical[alias] = key
		}
		byName[restaurantName(str(outlet, "name"))] = append(byName[restaurantName(str(outlet, "name"))], outlet)
		if brand := str(outlet, "brand"); brand != "" {
			byBrand[chainName(brand)] = append(byBrand[chainName(brand)], outlet)
		}
	}
	for _, restaurant := range curated {
		if publicCuratedRestaurant(restaurant) {
			byName[restaurantName(str(restaurant, "name"))] = append(byName[restaurantName(str(restaurant, "name"))], restaurant)
		}
	}
	resolve := func(row Row, rating bool) []string {
		keys, seen := []string{}, map[string]bool{}
		for _, original := range asStrings(row["outlet_keys"]) {
			key := canonical[original]
			outlet := active[key]
			if key == "" || seen[key] || (rating && str(row, "city") != str(outlet, "city")) || (!rating && !menuInCity(row, str(outlet, "city"))) {
				continue
			}
			seen[key] = true
			keys = append(keys, key)
		}
		return keys
	}
	sharedReference := func(menu Row) bool {
		candidates := []Row{}
		for _, name := range asStrings(menu["names"]) {
			candidates = append(candidates, byName[restaurantName(name)]...)
		}
		for _, brand := range asStrings(menu["brands"]) {
			candidates = append(candidates, byBrand[chainName(brand)]...)
		}
		for _, outlet := range candidates {
			if menuInCity(menu, str(outlet, "city")) && (str(menu, "branch") == "" || restaurantName(str(menu, "branch")) == restaurantName(str(outlet, "address"))) {
				return true
			}
		}
		return false
	}
	publicMenus, publicRatings := []Row{}, []Row{}
	for _, menu := range menus {
		keys := resolve(menu, false)
		if len(keys) == 0 && ((len(asStrings(menu["outlet_keys"])) > 0 && str(menu, "scope") != "shared") || !sharedReference(menu)) {
			continue
		}
		row := clone(menu)
		if len(asStrings(menu["outlet_keys"])) > 0 {
			row["outlet_keys"] = keys
		}
		publicMenus = append(publicMenus, row)
	}
	for _, rating := range ratings {
		keys := resolve(rating, true)
		if len(keys) == 0 {
			continue
		}
		row := clone(rating)
		row["outlet_keys"] = keys
		publicRatings = append(publicRatings, row)
	}
	return publicMenus, publicRatings
}
