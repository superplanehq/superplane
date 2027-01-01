package runner

import _ "embed"

//go:embed task_chat_final_reply.js
var TaskChatFinalReplyScript string

// TaskChatFinalReplyTaskFile ships the shared final-reply helper next to run.js.
func TaskChatFinalReplyTaskFile() TaskFile {
	return TaskFile{Path: "task_chat_final_reply.js", Content: TaskChatFinalReplyScript, Mode: "0644"}
}
