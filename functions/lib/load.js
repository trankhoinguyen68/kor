'use strict';

const { pathToFileURL } = require('node:url');

// require() cannot load an ES module graph that has a top-level await; the
// Firebase Functions runtime falls back to import() for those, so do the same.
async function loadModule(req, file) {
  try {
    return req(file);
  } catch (e) {
    if (e.code !== 'ERR_REQUIRE_ASYNC_MODULE') throw e;
    return import(pathToFileURL(req.resolve(file)).href);
  }
}

module.exports = { loadModule };
