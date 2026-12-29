# Comments and suggestions

Comments stand in a sidebar. "Comments" at the top of a page opens and closes it; on wide screens it is open when a page has comments, and a comment on some words stands beside them. Without JavaScript the comments are below the text. Select words in a page, or use the form in the sidebar. Two boxes can be ticked: "This is a correction" and "This is a bug report".

A correction (called a suggestion in the code and the JSON) with new wording becomes an exact edit that another editor can review and save in one step; any other correction opens the editor beside the request. The saved version names who suggested it. Comments are kept in the wiki file and its backups, not in the exported Markdown.

`GET /s/todo/suggestions?json` lists the open corrections for agents, `GET /s/todo/suggestions?bugs&json` the open bug reports. A page's text is not changed by a comment.
