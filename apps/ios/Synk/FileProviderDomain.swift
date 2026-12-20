// The app registers the File Provider domain (decision 0011); the
// extension never does. The system call is here, in the app, and the
// retries around it are in FileProviderModel, where the macOS tests
// reach them.

import FileProvider
import Foundation

extension FileProviderModel {
    /// Registers the app's domain with the system, trying again while the
    /// system can't find the extension yet (registerDomain(retryDelays:
    /// add:after:completion:)). `completion` runs on any queue.
    static func registerDomain(completion: @escaping (Error?) -> Void) {
        registerDomain(
            retryDelays: registrationRetryDelays,
            add: { done in
                NSFileProviderManager.add(FileProviderModel.fileProviderDomain(), completionHandler: done)
            },
            after: { delay, work in
                DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + delay, execute: work)
            },
            completion: completion
        )
    }
}
