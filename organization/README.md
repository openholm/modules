# organization

Business details of a site: type, legal details, phones, locations with addresses, opening hours and exceptions. They
are site settings (Settings → Organization, permission `organization.manage`), so a save is live at once.

Nothing is added unless the module is on for the site and SEO defaults say the site is published by an organization.

## Structured data

Through the `seo` module (`AddPublisher`, `AddNodes`):

- No location with premises: the publisher is an `Organization` (or the chosen non-local type) with the legal details,
  phone, e-mail and area served; a location without premises gives it an address.
- One location of a local type: the publisher takes that type (`Restaurant`, `Dentist`…) with the address, geo, map,
  phone, price range, opening hours and the exceptions that have not ended.
- Two or more: the publisher stays an organization; each location is a node `<site>#location-<key>` of its type with
  `parentOrganization` pointing to the publisher.

## Themes

`{{ with org . }}…{{ end }}` gives the business resolved to the page's language (nil when it does not apply):
`.Type`, `.LegalName`, `.Description`, `.TaxID`, `.VATID`, `.PriceRange`, `.Email`, `.AreaServed`, `.Phones`,
`.Locations`, `.Location "key"`, `.Raw`. A location has `.Key`, `.Name`, `.Address`, `.Street`, `.City`, `.Region`,
`.PostalCode`, `.Country`, `.Lat`, `.Lng`, `.MapURL`, `.Email`, `.Phones` (`.Number`, `.Href`, `.Label`), `.Hours`
(`.Days`, `.Time`, `.Closed`, `.Ranges`) and `.Exceptions` (`.From`, `.To`, `.Closed`, `.Time`, `.Note`).

The block `org-contacts` shows one location (by key) or all of them; override `block/org-contacts` in a theme. Day
names and the words "Closed" and "Open on map" are public strings (`organization.day.mo`…, `organization.closed`,
`organization.map`) that a theme or Settings → Theme texts may change.
