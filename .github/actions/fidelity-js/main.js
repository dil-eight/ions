const fs = require('fs');
console.log('=> main word=' + process.env.INPUT_WORD + ' unused=' + process.env.INPUT_UNUSED + ' state=' + (process.env.STATE_k || '-'));
console.log('=> main action=' + process.env.GITHUB_ACTION + ' path-set=' + (process.env.GITHUB_ACTION_PATH ? 'yes' : 'no'));
fs.appendFileSync(process.env.GITHUB_OUTPUT, 'result=made-' + process.env.INPUT_WORD + '\n');
console.log('::save-state name=k::kept');
