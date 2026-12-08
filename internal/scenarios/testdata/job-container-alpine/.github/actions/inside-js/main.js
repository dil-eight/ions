const fs = require('fs');
if (!fs.existsSync('/etc/alpine-release')) throw new Error('not in the container');
if (process.env.GITHUB_WORKSPACE !== '/__w/ions/ions') throw new Error('workspace is ' + process.env.GITHUB_WORKSPACE);
