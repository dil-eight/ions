const fs = require('fs');
fs.appendFileSync(process.env.GITHUB_STATE, 'word=' + process.env.INPUT_WORD + '\n');
console.log('=> main ' + process.env.INPUT_WORD + ' action=' + process.env.GITHUB_ACTION);
