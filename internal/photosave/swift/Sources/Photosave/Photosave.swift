import Foundation
#if os(iOS)
import Photos
import UIKit
#endif

func makeService() throws -> any Service {
    #if os(iOS)
    return PhotoSaver()
    #else
    throw NativeError.unsupported
    #endif
}

#if os(iOS)
final class PhotoSaver: Service, @unchecked Sendable {
    func save(path: String, video: Bool) async throws {
        let allowed = await PHPhotoLibrary.requestAuthorization(for: .addOnly)
        guard allowed == .authorized || allowed == .limited else { throw PhotosaveError.notAllowed }
        let file = URL(fileURLWithPath: path)
        do {
            // The file itself, so that its date, place and motion stay in it.
            try await PHPhotoLibrary.shared().performChanges {
                let options = PHAssetResourceCreationOptions()
                options.originalFilename = file.lastPathComponent
                PHAssetCreationRequest.forAsset().addResource(with: video ? .video : .photo, fileURL: file, options: options)
            }
        } catch {
            // The system shows more kinds of pictures than its library takes.
            guard !video, let png = UIImage(contentsOfFile: path)?.pngData() else { throw error }
            try await PHPhotoLibrary.shared().performChanges {
                PHAssetCreationRequest.forAsset().addResource(with: .photo, data: png, options: nil)
            }
        }
    }
}
#endif
