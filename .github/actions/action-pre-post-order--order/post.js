require('fs').appendFileSync(process.env.GITHUB_WORKSPACE + '/order', 'post ' + process.env.INPUT_LABEL + '\n');
