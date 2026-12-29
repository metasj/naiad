# Rename a page

"Rename this page" is at the foot of every page for signed-in editors. The page keeps its history, and a heading that repeats the title changes with it. The old title becomes a page tagged `redirect`, so links to it still work, also in a Naiad without this module. Renaming back works too: the two pages change places.

A new title that another page has is refused. Pictures and pages of tags keep their names, because other pages use those names in more ways than in links.

A tool asks the same with `POST /s/rename` and the fields `title` and `to`. A module that keeps something under a page's title moves it with the hook `Renamed`.
