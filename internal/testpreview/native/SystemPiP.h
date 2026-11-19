#import <AppKit/AppKit.h>

// Narrow declarations for Apple's private PiP framework. The system supplies
// the implementation. These are linked only into the local test helper.
NS_ASSUME_NONNULL_BEGIN
@class PIPViewController;
@protocol PIPViewControllerDelegate <NSObject>
@optional
- (void)pipDidClose:(PIPViewController *)pip;
- (void)pipActionPlay:(PIPViewController *)pip;
- (void)pipActionPause:(PIPViewController *)pip;
- (void)pipActionStop:(PIPViewController *)pip;
@end

@interface PIPViewController : NSViewController
@property(nonatomic, weak, nullable) id<PIPViewControllerDelegate> delegate;
@property(nonatomic) BOOL playing;
@property(nonatomic) NSSize aspectRatio;
- (void)presentViewControllerAsPictureInPicture:(NSViewController *)controller NS_SWIFT_NAME(present(_:));
@end
NS_ASSUME_NONNULL_END
