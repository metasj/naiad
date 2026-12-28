# Tags as categories

`/tags` lists them. The page `t/NAME`, at the address `/t/NAME`, describes a tag, and the tags on that page are its parents, so a tree needs nothing but plain pages. A tag's page shows its parents, siblings and children with the number of pages in each.

Tags themselves are part of Naiad Light, which lists the pages of a tag. This module adds the tree and the counts, in tables of its own.

A tag is structural when its own page carries the tag `structural`: it says where a page came from or what state it is in. Readers do not see such tags at the foot of a page or in `/tags`; signed-in editors find them under "Origin and state". Their pages stay, so a page about an import can link to them. `/tags/orphans` lists articles without a topical tag. Pages with a structural tag that also has the parent `not an article`, such as `redirect`, are left out of it.

All subwikis share the tags. A tag's page can show only some of its pages, by subwiki or collection, language and other tags, and the choice is in the address: `/t/grain?in=Britannica&lang=fr&with=plants`. Two values of one kind mean either of them; two tags mean both.

A tag was `tag:NAME` before. Such links and addresses still work.
