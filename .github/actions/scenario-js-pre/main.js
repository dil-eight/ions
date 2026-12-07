const fs = require('fs');
if (!fs.existsSync(process.env.RUNNER_TEMP + '/scenario-pre-ran')) throw new Error('pre did not run');
fs.appendFileSync(process.env.GITHUB_OUTPUT, `word=${process.env.INPUT_WORD}\n`);
