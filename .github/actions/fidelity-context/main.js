const show = (name) => (process.env[name] === undefined ? 'unset' : '[' + process.env[name] + ']');
console.log('=> js GITHUB_ACTION_REPOSITORY=' + show('GITHUB_ACTION_REPOSITORY') + ' GITHUB_ACTION_REF=' + show('GITHUB_ACTION_REF'));
