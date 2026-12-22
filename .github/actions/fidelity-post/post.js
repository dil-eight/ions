console.log('=> post ' + process.env.INPUT_WORD + ' state=' + (process.env.STATE_word || '-') + ' action=' + process.env.GITHUB_ACTION);
if (process.env.INPUT_FAIL === 'true') {
  console.log('::error::the post of ' + process.env.INPUT_WORD + ' failed');
  process.exit(1);
}
