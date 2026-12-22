const env = process.env;
if (env['INPUT_SOME-INPUT'] !== 'given') throw new Error('INPUT_SOME-INPUT=' + env['INPUT_SOME-INPUT']);
if (env['INPUT_MIXED_CASE'] !== 'value') throw new Error('INPUT_MIXED_CASE=' + env['INPUT_MIXED_CASE']);
