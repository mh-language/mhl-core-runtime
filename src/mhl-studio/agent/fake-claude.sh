#!/bin/sh
# Stands in for the claude CLI in chat.mh's tests: reads the prompt, answers
# in Claude Code's stream-json shape.
cat >/dev/null
# chat.mh must turn background tasks off, or a command the CLI leaves behind
# keeps the turn open (see ClaudeCoder).
if [ "${CLAUDE_CODE_DISABLE_BACKGROUND_TASKS:-}" != 1 ]; then
    echo "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS is not set" >&2
    exit 1
fi
echo '{"type":"system","subtype":"init","session_id":"s-test"}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"Stand-in reply.","session_id":"s-test"}'
