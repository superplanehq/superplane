"use strict";

function isPostMessageTool(name) {
  const value = String(name || "");
  return value === "post_message" || value.endsWith("__post_message") || value.endsWith("_post_message");
}

function postMessageText(input) {
  if (!input || typeof input !== "object") {
    return "";
  }
  return String(input.text || "").trim();
}

// shouldPostFinalReply is false when the turn already posted this exact text.
function shouldPostFinalReply(finalText, lastPostedText) {
  const text = String(finalText || "").trim();
  if (!text) {
    return false;
  }
  return text !== String(lastPostedText || "").trim();
}

function notePostMessage(lastPostedText, name, input) {
  if (!isPostMessageTool(name)) {
    return lastPostedText;
  }
  const text = postMessageText(input);
  return text || lastPostedText;
}

// postFinalChatReply saves the assistant's last reply when that text was
// not the last post_message of the turn.
async function postFinalChatReply(options) {
  const env = (options && options.env) || process.env;
  const chatID = String(env.SUPERPLANE_TASK_CHAT_ID || "").trim();
  const text = String((options && options.text) || "").trim();
  const posted = String(options && options.postText != null ? options.postText : (options && options.text) || "").trim();
  if (!chatID || !shouldPostFinalReply(text, options && options.lastPostedText)) {
    return false;
  }
  if (options && options.request) {
    await options.request("POST", "/api/v1/runner/task-chat/messages", { text: posted });
    return true;
  }
  try {
    const { createClient } = require("./superplane_mcp/client");
    await createClient(env).request("POST", "/api/v1/runner/task-chat/messages", { text: posted });
  } catch (err) {
    const write = options && options.writeError;
    const message = `task chat final reply was not saved: ${err.message}\n`;
    if (write) {
      write(message);
    } else {
      process.stderr.write(message);
    }
    return false;
  }
  return true;
}

module.exports = {
  isPostMessageTool,
  notePostMessage,
  postFinalChatReply,
  postMessageText,
  shouldPostFinalReply,
};
