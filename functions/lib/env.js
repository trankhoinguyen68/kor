'use strict';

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

module.exports = { firebaseConfig };
