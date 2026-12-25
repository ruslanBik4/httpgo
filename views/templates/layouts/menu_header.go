/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package layouts

import "strings"

// SplitCart takes the cart out of the top menu: the item named "cart" or linked
// to .../cart is the accent button of the header (HeaderBarHTML), not a menu item
func (m Menu) SplitCart() (nav Menu, cart *ItemMenu) {
	nav = make(Menu, 0, len(m))
	for _, item := range m {
		if cart == nil && item != nil && item.isCart() {
			cart = item
			continue
		}
		nav = append(nav, item)
	}

	return nav, cart
}

func (m *ItemMenu) isCart() bool {
	link := strings.TrimRight(strings.ToLower(m.Link), "/")
	return strings.EqualFold(m.Name, "cart") || strings.HasSuffix(link, "/cart")
}

// menuIcons: the icons of the items of the top menu by a word of their name or
// link (stroke icons, 24x24, the color of the text); the first that fits wins
var menuIcons = []struct {
	words []string
	svg   string
}{
	{[]string{"contact"}, // a phone
		`<path d="M22 16.92v3a2 2 0 0 1-2.18 2 19.79 19.79 0 0 1-8.63-3.07 19.5 19.5 0 0 1-6-6A19.79 19.79 0 0 1 2.12 4.18 2 2 0 0 1 4.11 2h3a2 2 0 0 1 2 1.72c.13.96.36 1.9.7 2.81a2 2 0 0 1-.45 2.11L8.09 9.91a16 16 0 0 0 6 6l1.27-1.27a2 2 0 0 1 2.11-.45c.91.34 1.85.57 2.81.7A2 2 0 0 1 22 16.92z"/>`},
	{[]string{"about"}, // i in a circle
		`<circle cx="12" cy="12" r="10"/><path d="M12 16v-4M12 8h.01"/>`},
	{[]string{"delivery", "shipping"}, // a truck
		`<path d="M1 3h15v13H1zM16 8h4l3 3v5h-7z"/><circle cx="5.5" cy="18.5" r="2.5"/><circle cx="18.5" cy="18.5" r="2.5"/>`},
	{[]string{"action", "offer", "sale", "promo", "discount"}, // a tag
		`<path d="M20.59 13.41l-7.17 7.17a2 2 0 0 1-2.83 0L2 12V2h10l8.59 8.59a2 2 0 0 1 0 2.82z"/><path d="M7 7h.01"/>`},
	{[]string{"office", "admin", "account", "cabinet"}, // a briefcase
		`<rect x="2" y="7" width="20" height="14" rx="2"/><path d="M16 21V5a2 2 0 0 0-2-2h-4a2 2 0 0 0-2 2v16"/>`},
	{[]string{"blog", "news"}, // a page
		`<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6M16 13H8M16 17H8"/>`},
	{[]string{"faq", "help"}, // ? in a circle
		`<circle cx="12" cy="12" r="10"/><path d="M9.09 9a3 3 0 0 1 5.83 1c0 2-3 3-3 3M12 17h.01"/>`},
	{[]string{"api", "doc", "source", "code"}, // </>
		`<path d="m16 18 6-6-6-6M8 6l-6 6 6 6"/>`},
	{[]string{"form"}, // a clipboard
		`<rect x="8" y="2" width="8" height="4" rx="1"/><path d="M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2M9 12h6M9 16h4"/>`},
	{[]string{"theme", "style", "design"}, // a palette
		`<path d="M12 22a10 10 0 1 1 10-10c0 2.5-2 3.5-4 3.5h-2a2 2 0 0 0-1.5 3.3A1.9 1.9 0 0 1 12 22z"/><circle cx="7.5" cy="10.5" r="1"/><circle cx="12" cy="7" r="1"/><circle cx="16.5" cy="10.5" r="1"/>`},
	{[]string{"table", "data"}, // a grid
		`<rect x="3" y="3" width="18" height="18" rx="2"/><path d="M3 9h18M3 15h18M9 3v18"/>`},
	{[]string{"report", "stat", "analytic", "chart"}, // bars
		`<path d="M3 3v18h18M8 17v-5M13 17V8M18 17v-9"/>`},
	{[]string{"user", "profile"}, // a person
		`<circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/>`},
	// the last one: "shop" is in the links of the other pages of a shop too
	{[]string{"home", "catalog", "products", "shop", "main", "index"}, // a house
		`<path d="M3 10.5 12 3l9 7.5V20a1 1 0 0 1-1 1h-5v-6H9v6H4a1 1 0 0 1-1-1z"/>`},
}

// Icon is the icon of the item in the header (RenderTopMenu): "" when none fits.
// The name is matched first ("contacts" - a phone), then the link ("/shop/page/contacts"),
// then the label (the items of a menu without names and links: "API Rest Docs" of "#");
// the link "/" is the house.
func (m *ItemMenu) Icon() string {
	name, link := strings.ToLower(m.Name), strings.ToLower(m.Link)
	if link == "#" {
		link = ""
	}
	for _, s := range []string{name, link, strings.ToLower(m.Label)} {
		for _, icon := range menuIcons {
			for _, w := range icon.words {
				if s != "" && strings.Contains(s, w) {
					return menuIcon(icon.svg)
				}
			}
		}
	}
	if link == "/" {
		return menuIcon(menuIcons[len(menuIcons)-1].svg)
	}

	return ""
}

func menuIcon(paths string) string {
	return `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" ` +
		`stroke-linecap="round" stroke-linejoin="round">` + paths + `</svg>`
}

// HasSub: the item opens a panel in the header (RenderTopMenu) - its submenu or its
// own Content (the list of the themes, say)
func (m *ItemMenu) HasSub() bool {
	return len(m.SubMenu) > 0 || strings.TrimSpace(m.Content) != ""
}

// NoLink: the item leads nowhere by itself ("" or "#") - in the header it is the
// button of its panel
func (m *ItemMenu) NoLink() bool {
	link := strings.TrimSpace(m.Link)
	return link == "" || link == "#"
}

// SubClass is the class of the panel of the item: a long submenu is in two columns
func (m *ItemMenu) SubClass() string {
	if len(m.SubMenu) > 10 {
		return "hdr-sub hdr-sub-wide"
	}

	return "hdr-sub"
}
