const fs = require('fs');
const name = process.env['INPUT_NAME'];
fs.appendFileSync(process.env.GITHUB_OUTPUT, `greeting=hello ${name}\n`);
fs.appendFileSync(process.env.GITHUB_OUTPUT, 'state=from main\n');
fs.appendFileSync(process.env.GITHUB_STATE, 'main=ran\n');
