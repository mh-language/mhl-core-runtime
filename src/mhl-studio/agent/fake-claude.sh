#!/bin/sh
# Stands in for the claude CLI in chat.mh's tests: reads the prompt, answers
# in Claude Code's stream-json shape.
cat >/dev/null
echo '{"type":"system","subtype":"init","session_id":"s-test"}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"Stand-in reply.","session_id":"s-test"}'
