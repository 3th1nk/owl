#!/usr/bin/env node
// owl launcher: resolves the native binary from the platform-specific
// optional dependency installed alongside this package and execs it with all
// arguments passed through unchanged (exit code and signals forwarded).

'use strict';

const { spawn } = require('child_process');
const path = require('path');

const PACKAGES = {
  'darwin-arm64': '@3th1nk/owl-darwin-arm64',
  'darwin-x64': '@3th1nk/owl-darwin-x64',
  'linux-arm64': '@3th1nk/owl-linux-arm64',
  'linux-x64': '@3th1nk/owl-linux-x64',
  'win32-x64': '@3th1nk/owl-win32-x64',
};

const key = `${process.platform}-${process.arch}`;
const pkg = PACKAGES[key];
if (!pkg) {
  console.error(`owl has no prebuilt binary for ${process.platform}/${process.arch}.`);
  console.error('Install from source: go install github.com/3th1nk/owl/cmd/owl@latest');
  console.error('Or download a release: https://github.com/3th1nk/owl/releases');
  process.exit(1);
}

let bin;
try {
  const dir = path.dirname(require.resolve(`${pkg}/package.json`));
  bin = path.join(dir, 'bin', process.platform === 'win32' ? 'owl.exe' : 'owl');
} catch {
  console.error(`owl: the binary package ${pkg} is missing (npm skipped or dropped it).`);
  console.error('Reinstall with: npm install -g @3th1nk/owl');
  console.error('Or download a release: https://github.com/3th1nk/owl/releases');
  process.exit(1);
}

const child = spawn(bin, process.argv.slice(2), { stdio: 'inherit' });
child.on('error', (err) => {
  console.error(`owl: failed to start ${bin}: ${err.message}`);
  process.exit(1);
});
child.on('close', (code, signal) => {
  if (signal) {
    // die the way the child died so the shell reports the same status
    process.kill(process.pid, signal);
  } else {
    process.exit(code);
  }
});
