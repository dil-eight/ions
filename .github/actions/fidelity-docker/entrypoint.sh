#!/bin/sh
echo "=> docker args=$# first=$1 second=$2 input=$INPUT_WHO env=$FROM_ACTION step-env=$FROM_STEP"
echo "=> docker action=$GITHUB_ACTION workspace=$GITHUB_WORKSPACE home=$HOME ci=$CI"
echo "message=said-$1" >> "$GITHUB_OUTPUT"
echo "::save-state name=k::kept"
test -f /github/workspace/.github/actions/fidelity-docker/Dockerfile && echo "=> workspace is mounted"
echo "written" > /github/workspace/from-docker.txt
