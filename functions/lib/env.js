'use strict';

const { createRequire } = require('node:module');

/**
 * The FIREBASE_CONFIG Cloud Functions gives the Admin SDK. Without a bucket and
 * a database URL, getStorage().bucket() and getDatabase() throw when called
 * with no name. Both stay on Google, so they are told apart by configuration.
 */
function firebaseConfig(project, env = process.env) {
  const config = { projectId: project };
  if (env.STORAGE_BUCKET) config.storageBucket = env.STORAGE_BUCKET;
  if (env.DATABASE_URL) config.databaseURL = env.DATABASE_URL;
  return JSON.stringify(config);
}

/**
 * Points the codebase's Firestore SDK at FIRESTORE_EMULATOR_HOST and removes the
 * variable, which the SDK reads only while it is being set up. Code that looks
 * at it to tell a test run from production then sees production, which this is.
 *
 * @param {NodeRequire} req   resolves from the codebase
 * @returns {boolean} false when the variable had to stay
 */
function hideEmulatorHost(req, env = process.env) {
  const host = env.FIRESTORE_EMULATOR_HOST;
  if (!host) return true;
  const classes = new Set();
  for (const from of ['firebase-admin/firestore', null]) {
    try {
      const r = from ? createRequire(req.resolve(from)) : req;
      classes.add(r('@google-cloud/firestore').Firestore);
    } catch (e) {
      if (e.code !== 'MODULE_NOT_FOUND' && e.code !== 'ERR_PACKAGE_PATH_NOT_EXPORTED') throw e;
    }
  }
  const setup = 'validateAndApplySettings';
  if (!classes.size || [...classes].some((c) => typeof c.prototype[setup] !== 'function')) return false;
  for (const { prototype } of classes) {
    const original = prototype[setup];
    prototype[setup] = function (...args) {
      env.FIRESTORE_EMULATOR_HOST = host;
      try {
        return original.apply(this, args);
      } finally {
        delete env.FIRESTORE_EMULATOR_HOST;
      }
    };
  }
  delete env.FIRESTORE_EMULATOR_HOST;
  return true;
}

module.exports = { firebaseConfig, hideEmulatorHost };
