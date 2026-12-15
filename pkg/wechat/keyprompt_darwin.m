#import <Cocoa/Cocoa.h>
#import <dispatch/dispatch.h>
#import <stdlib.h>
#import <string.h>

char *showDarwinKeyPrompt(const char *account) {
	__block char *result = NULL;
	void (^prompt)(void) = ^{
		@autoreleasepool {
			NSString *accountName = [NSString stringWithUTF8String:account];
			NSAlert *alert = [[[NSAlert alloc] init] autorelease];
			alert.messageText = @"输入微信数据库密钥";
			alert.informativeText = [NSString stringWithFormat:@"账号 %@ 的 64 位数据库密钥（主密钥或原始密钥）。密钥仅保存在本次运行内存中。", accountName];
			[alert addButtonWithTitle:@"使用此密钥"];
			[alert addButtonWithTitle:@"取消"];

			NSSecureTextField *input = [[[NSSecureTextField alloc] initWithFrame:NSMakeRect(0, 0, 360, 24)] autorelease];
			input.placeholderString = @"64 位十六进制密钥";
			alert.accessoryView = input;
			[alert.window setInitialFirstResponder:input];

			NSApplication *application = [NSApplication sharedApplication];
			[application activateIgnoringOtherApps:YES];
			if ([alert runModal] == NSAlertFirstButtonReturn) {
				const char *value = input.stringValue.UTF8String;
				if (value != NULL) {
					result = strdup(value);
				}
			}
		}
	};
	if (NSThread.isMainThread) {
		prompt();
	} else {
		dispatch_sync(dispatch_get_main_queue(), prompt);
	}
	return result;
}
