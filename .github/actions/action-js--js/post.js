const fs = require('fs');
if (process.env.STATE_main !== 'ran') throw new Error('the state of main is missing in post');
fs.writeFileSync(process.env.GITHUB_WORKSPACE + '/post-ran', 'yes\n');
