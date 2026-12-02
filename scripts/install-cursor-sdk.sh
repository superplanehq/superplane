#!/bin/sh
set -eu

npm install --prefix /opt/cursor-sdk --no-audit --no-fund @cursor/sdk@1.5.3
node -e 'const { Agent, Cursor } = require("/opt/cursor-sdk/node_modules/@cursor/sdk"); if (!Agent.create || !Cursor.auth?.login) process.exit(1)'
