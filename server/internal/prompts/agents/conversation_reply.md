{{if eq .Language "zh-Hans"}}上轮只在正文向用户提问。先读用户的新回复；若仍待拍板，用 ask_user 或 task_review needs_user 补卡。不要重复已回答的问题。此提醒不是授权，没有默认决定，不强制阻止结束回合。
{{else if eq .Language "ja"}}前のターンでは本文だけでユーザーに判断を求めました。まず新しい返信を読み、判断がまだ必要なら ask_user または task_review needs_user でカードを作成してください。回答済みの質問は繰り返さないでください。この通知は承認でも既定の判断でもなく、ターンの終了は妨げません。
{{else}}Your previous turn asked for a user decision only in prose. Read the user's new reply first; if a decision is still needed, send an ask_user or task_review needs_user card. Do not repeat answered questions. This reminder is neither authorization nor a default decision. Finishing a turn remains allowed.
{{end}}
