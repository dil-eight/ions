require('fs').appendFileSync(process.env.GITHUB_WORKSPACE + '/order', 'main ' + process.env.INPUT_LABEL + '\n');
