import { webview } from '@kit.ArkWeb';
import { util } from '@kit.ArkTS';
import {
  buildSandboxedHTMLDocument,
  clampHTMLCardHeight,
  encodeHtmlUtf8Base64,
  HTMLCardActionState,
  HTMLCardRequest,
  HTMLExecutionBudget,
  isAllowedSandboxSubresourceUrl,
  isSandboxInitialLoadUrl,
  parseHTMLCardBridgeMessage
} from '../core/AssistantHTMLCard';
import type { ExtensionPresentation } from '../core/ExtensionPresentation';
import type { ExtensionViewRecord } from '../core/ExtensionViewTree';
import { assistantViewOpenTarget } from '../models/AssistantView';
import { Wire } from '../models/Wire';
import { Colors } from '../design/Colors';
import { ButtonStyles } from '../design/Controls';
import { IconActions } from '../design/IconActions';
import { tr } from '../design/Strings';
import { Tokens } from '../design/Tokens';
import { NativeEnvironment, nativeEnvironment } from '../platform/NativeEnvironment';

class HTMLCardBridgeHost {
  private readonly onPost: (rawJson: string) => void;

  constructor(onPost: (rawJson: string) => void) {
    this.onPost = onPost;
  }

  post(rawJson: string): void {
    this.onPost(rawJson);
  }
}

/** Sandboxed HTML card renderer for AssistantViewModel with strict isolation and native action confirmation. */
@ComponentV2
export struct AssistantHTMLCard {
  @Require @Param model: ExtensionPresentation;
  @Require @Param item: ExtensionViewRecord;
  @Require @Param componentKey: string;
  @Param active: boolean = true;
  @Param autoRun: boolean = true;
  @Event onOpenLink: (address: string) => void = (_address: string): void => {};

  @Local private env: NativeEnvironment = nativeEnvironment;
  @Local private onScreen: boolean = false;
  @Local private stopped: boolean = false;
  @Local private running: boolean = false;
  @Local private expanded: boolean = false;
  @Local private budgetOwned: boolean = false;
  @Local private webEpoch: number = 0;

  private inlineController: webview.WebviewController = new webview.WebviewController();
  private modalController: webview.WebviewController = new webview.WebviewController();
  private inlineAttached: boolean = false;
  private modalAttached: boolean = false;
  private allowInlineBlankLoad: boolean = true;
  private allowModalBlankLoad: boolean = true;
  private inlineDocPending: boolean = false;
  private modalDocPending: boolean = false;
  private instanceNonce: string = '';
  private loadedSignature: string = '';
  private executionOwner: string = util.generateRandomUUID();
  private actionState: HTMLCardActionState = new HTMLCardActionState();
  private unsubscribeBudget: (() => void) | undefined = undefined;
  private readonly bridgeProxy: HTMLCardBridgeHost = new HTMLCardBridgeHost((rawJson: string): void => {
    this.handleBridgePost(rawJson);
  });

  aboutToAppear(): void {
    this.unsubscribeBudget = HTMLExecutionBudget.shared.subscribe(() => {
      this.syncBudget();
    });
    this.syncBudget();
  }

  aboutToDisappear(): void {
    this.unsubscribeBudget?.();
    this.unsubscribeBudget = undefined;
    this.teardownExecution();
  }

  private isExecutionEnabled(): boolean {
    return this.model.htmlExecutionEnabled === true;
  }

  private isBridgeEnabled(): boolean {
    return this.model.htmlBridgeEnabled === true && !!Wire.text(this.item, 'key');
  }

  private isAnswered(): boolean {
    return this.model.htmlAnswered === true;
  }

  private htmlSource(): string {
    return Wire.text(this.item, 'html');
  }

  private cardTitle(): string {
    return Wire.text(this.item, 'title');
  }

  private cardHeight(): number {
    const raw = this.item['height'];
    return clampHTMLCardHeight(typeof raw === 'number' ? raw as number : undefined);
  }

  private fallbackText(): string {
    return Wire.text(this.item, 'fallback') || this.model.htmlFallbackText || '';
  }

  private isEligible(): boolean {
    return (
      this.isExecutionEnabled() &&
      this.active &&
      this.env.foreground &&
      this.onScreen &&
      (this.running || (this.autoRun && !this.stopped))
    );
  }

  private isExecuting(): boolean {
    return this.isEligible() && this.budgetOwned && HTMLExecutionBudget.shared.has(this.executionOwner);
  }

  private syncBudget(): void {
    const eligible = this.isEligible();
    if (eligible) {
      const acquired = HTMLExecutionBudget.shared.acquire(this.executionOwner);
      if (this.budgetOwned !== acquired) {
        this.budgetOwned = acquired;
        if (!acquired) {
          this.resetWebControllers();
        }
      }
    } else {
      if (this.budgetOwned || HTMLExecutionBudget.shared.has(this.executionOwner)) {
        this.teardownControllersOnly();
        HTMLExecutionBudget.shared.release(this.executionOwner);
      }
      this.budgetOwned = false;
    }
  }

  private teardownControllersOnly(): void {
    this.actionState.dismiss();
    this.instanceNonce = '';
    this.loadedSignature = '';
    this.resetControllerToBlank(this.inlineController, true);
    this.resetControllerToBlank(this.modalController, false);
  }

  private teardownExecution(): void {
    this.onScreen = false;
    this.running = false;
    this.expanded = false;
    this.teardownControllersOnly();
    this.budgetOwned = false;
    HTMLExecutionBudget.shared.release(this.executionOwner);
  }

  private resetWebControllers(): void {
    this.actionState.dismiss();
    this.instanceNonce = '';
    this.loadedSignature = '';
    this.resetControllerToBlank(this.inlineController, true);
    this.resetControllerToBlank(this.modalController, false);
  }

  private resetControllerToBlank(controller: webview.WebviewController, inline: boolean): void {
    const attached = inline ? this.inlineAttached : this.modalAttached;
    if (!attached) return;
    if (inline) {
      this.allowInlineBlankLoad = true;
      this.inlineDocPending = false;
    } else {
      this.allowModalBlankLoad = true;
      this.modalDocPending = false;
    }
    try {
      controller.stop();
      controller.loadUrl('about:blank');
    } catch (_) {}
  }

  private stopExecution(): void {
    this.running = false;
    this.stopped = true;
    this.expanded = false;
    this.syncBudget();
  }

  private startExecution(): void {
    this.stopped = false;
    this.running = true;
    this.actionState.restart();
    this.loadedSignature = '';
    this.webEpoch++;
    this.syncBudget();
  }

  @Monitor('active', 'env.foreground')
  visibilityOrForegroundChanged(): void {
    if (!this.active || !this.env.foreground) {
      this.expanded = false;
    }
    this.syncBudget();
  }

  @Monitor('item', 'model.viewVersion', 'model.revision', 'env.dark')
  sourceOrThemeChanged(): void {
    this.actionState.dismiss();
    this.loadedSignature = '';
    this.syncBudget();
    if (this.isExecuting()) {
      this.loadIntoController(this.expanded ? this.modalController : this.inlineController, !this.expanded);
    }
  }

  private visibleAreaChanged(visible: boolean, ratio: number): void {
    const next = visible && ratio >= 0.25;
    if (this.onScreen === next) return;
    this.onScreen = next;
    if (!next && !this.expanded) {
      this.actionState.dismiss();
    }
    this.syncBudget();
  }

  private loadIntoController(controller: webview.WebviewController, inline: boolean): void {
    const attached = inline ? this.inlineAttached : this.modalAttached;
    if (!attached || !this.isExecuting()) return;
    const html = this.htmlSource();
    const sig = JSON.stringify([html, this.model.viewVersion, this.env.dark, inline ? 'inline' : 'modal', this.webEpoch]);
    if (sig === this.loadedSignature && this.instanceNonce) return;
    this.loadedSignature = sig;
    this.instanceNonce = util.generateRandomUUID();
    const doc = buildSandboxedHTMLDocument(html, this.instanceNonce, this.env.dark);
    if (inline) {
      this.allowInlineBlankLoad = true;
      this.inlineDocPending = true;
    } else {
      this.allowModalBlankLoad = true;
      this.modalDocPending = true;
    }
    try {
      controller.loadData(encodeHtmlUtf8Base64(doc), 'text/html', 'base64');
    } catch (_) {
      this.stopExecution();
    }
  }

  private handleLoadIntercept(reqUrl: string, isMainFrame: boolean, inline: boolean): boolean {
    const allowBlank = inline ? this.allowInlineBlankLoad : this.allowModalBlankLoad;
    if (isMainFrame && allowBlank && isSandboxInitialLoadUrl(reqUrl)) {
      return false;
    }
    return true;
  }

  private handlePageEnd(inline: boolean, url: string): void {
    const normalized = (url || '').trim().toLowerCase();
    if (!normalized || normalized === 'about:blank') return;
    if (inline) {
      if (this.inlineDocPending) {
        this.inlineDocPending = false;
        this.allowInlineBlankLoad = false;
      }
    } else {
      if (this.modalDocPending) {
        this.modalDocPending = false;
        this.allowModalBlankLoad = false;
      }
    }
  }

  private handleInterceptRequest(reqUrl: string): WebResourceResponse {
    if (isAllowedSandboxSubresourceUrl(reqUrl)) {
      const pass: WebResourceResponse | null = null;
      return pass!;
    }
    const blocked = new WebResourceResponse();
    blocked.setResponseCode(403);
    blocked.setReasonMessage('Forbidden');
    blocked.setResponseData('');
    blocked.setResponseEncoding('utf-8');
    blocked.setResponseMimeType('text/plain');
    blocked.setResponseIsReady(true);
    return blocked;
  }

  private handleBridgePost(rawJson: string): void {
    if (!this.isExecuting() || !this.isBridgeEnabled() || !this.instanceNonce) return;
    const parsed = parseHTMLCardBridgeMessage(
      rawJson,
      this.instanceNonce,
      true,
      (candidateUrl: string): boolean => !!assistantViewOpenTarget(candidateUrl)
    );
    if (!parsed) return;
    const answered = this.isAnswered();
    if (!this.actionState.receive(parsed, answered)) return;
    const capturedNonce = this.instanceNonce;
    const capturedVersion = this.model.viewVersion;
    const title = tr(parsed.kind === 'open' ? 'html_card_confirm_open_title' : 'html_card_confirm_reply_title');
    const message = parsed.kind === 'open' ? parsed.url : parsed.text;
    const confirmLabel = tr(parsed.kind === 'open' ? 'html_card_open_action' : 'html_card_send_action');

    this.getUIContext().showAlertDialog({
      title: title,
      message: message,
      cancel: (): void => {
        this.actionState.decline();
      },
      primaryButton: {
        value: tr('cancel'),
        action: (): void => {
          this.actionState.decline();
        }
      },
      secondaryButton: {
        value: confirmLabel,
        action: (): void => {
          this.confirmBridgeRequest(parsed, capturedNonce, capturedVersion);
        }
      }
    });
  }

  private confirmBridgeRequest(request: HTMLCardRequest, capturedNonce: string, capturedVersion: number): void {
    if (
      !this.isExecuting() ||
      this.instanceNonce !== capturedNonce ||
      this.model.viewVersion !== capturedVersion ||
      !this.actionState.approve(request, this.isAnswered())
    ) {
      this.actionState.decline();
      return;
    }
    if (!this.model.performHTMLAction) {
      this.actionState.complete(request, false);
      if (request.kind === 'open') {
        this.onOpenLink(request.url);
      }
      return;
    }
    this.model.performHTMLAction(Wire.text(this.item, 'key') || this.componentKey, request, capturedVersion)
      .then((ok: boolean): void => {
        this.actionState.complete(request, ok);
      })
      .catch((): void => {
        this.actionState.complete(request, false);
      });
  }

  @Builder
  private sandboxedWeb(controller: webview.WebviewController, inline: boolean, heightValue: number | string) {
    Web({ src: '', controller: controller, incognitoMode: true })
      .javaScriptAccess(true)
      .fileAccess(false)
      .domStorageAccess(false)
      .databaseAccess(false)
      .geolocationAccess(false)
      .onlineImageAccess(false)
      .blockNetwork(true)
      .multiWindowAccess(false)
      .allowWindowOpenMethod(false)
      .javaScriptProxy({
        object: this.bridgeProxy,
        name: '__personaHost',
        methodList: ['post'],
        controller: controller
      })
      .onControllerAttached((): void => {
        if (inline) this.inlineAttached = true;
        else this.modalAttached = true;
        this.loadIntoController(controller, inline);
      })
      .onLoadIntercept((event): boolean => {
        return this.handleLoadIntercept(event.data.getRequestUrl(), event.data.isMainFrame(), inline);
      })
      .onPageEnd((event): void => {
        this.handlePageEnd(inline, event?.url || '');
      })
      .onInterceptRequest((event): WebResourceResponse => {
        return this.handleInterceptRequest(event.request.getRequestUrl());
      })
      .onAlert((event): boolean => {
        event.result.handleCancel();
        return true;
      })
      .onConfirm((event): boolean => {
        event.result.handleCancel();
        return true;
      })
      .onPrompt((event): boolean => {
        event.result.handleCancel();
        return true;
      })
      .onPermissionRequest((event): void => {
        event.request.deny();
      })
      .onRenderExited((_event): void => {
        this.stopExecution();
      })
      .width('100%')
      .height(heightValue)
      .borderRadius(Tokens.radiusControl)
      .clip(true)
  }

  @Builder
  private expandedModal() {
    Column({ space: Tokens.gap }) {
      Row({ space: Tokens.gap }) {
        Text(this.cardTitle() || tr('html_card_sandbox_badge'))
          .fontSize(Tokens.typeSize('cardTitle', this.env.isCompactSlab))
          .minFontScale(Tokens.typeMinScale('cardTitle'))
          .maxFontScale(Tokens.typeMaxScale('cardTitle'))
          .fontWeight(FontWeight.Medium)
          .fontColor(Colors.ink)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .layoutWeight(1)
        Button({ type: ButtonType.Circle }) {
          SymbolGlyph(IconActions.symbol('close')).fontSize(Tokens.symbolFont).fontColor([IconActions.color('close', false)])
        }
        .attributeModifier(ButtonStyles.icon)
        .accessibilityText(tr('close'))
        .bindTips(tr('close'))
        .onClick((): void => {
          this.expanded = false;
          this.modalAttached = false;
          this.loadedSignature = '';
        })
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      Text(tr('html_card_sandbox_badge'))
        .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
        .minFontScale(Tokens.typeMinScale('caption'))
        .maxFontScale(Tokens.typeMaxScale('caption'))
        .fontColor(Colors.secondary)
        .width('100%')

      if (this.isExecuting()) {
        this.sandboxedWeb(this.modalController, false, '100%')
      }
    }
    .padding(Tokens.page)
    .width('100%')
    .height('100%')
    .backgroundColor(Colors.surface)
  }

  build() {
    Column({ space: Tokens.gap }) {
      if (this.cardTitle()) {
        Text(this.cardTitle())
          .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
          .minFontScale(Tokens.typeMinScale('secondary'))
          .maxFontScale(Tokens.typeMaxScale('secondary'))
          .fontWeight(FontWeight.Medium)
          .fontColor(Colors.ink)
          .maxLines(2)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .width('100%')
      }
      Row({ space: Tokens.spaceSm }) {
        Text(tr('html_card_sandbox_badge'))
          .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
          .minFontScale(Tokens.typeMinScale('caption'))
          .maxFontScale(Tokens.typeMaxScale('caption'))
          .fontColor(Colors.secondary)
          .padding({ left: 8, right: 8, top: 3, bottom: 3 })
          .backgroundColor(Colors.control)
          .borderRadius(Tokens.radiusCapsule)
          .flexShrink(0)
          .id('assistant.html.badge')
        Blank().layoutWeight(1)
        if (this.isExecuting()) {
          Button({ type: ButtonType.Circle }) {
            SymbolGlyph($r('sys.symbol.arrow_up_left_and_arrow_down_right')).fontSize('17vp').fontColor([Colors.link])
          }
          .width(32)
          .height(32)
          .padding(0)
          .backgroundColor(Colors.control)
          .responseRegion(ButtonStyles.touchRegion(32))
          .accessibilityText(tr('html_card_expand'))
          .bindTips(tr('html_card_expand'))
          .onClick((): void => {
            this.modalAttached = false;
            this.loadedSignature = '';
            this.expanded = true;
          })
          .id('assistant.html.expand')

          Button({ type: ButtonType.Circle }) {
            SymbolGlyph(IconActions.symbol('knowledge_recording_stop')).fontSize('17vp').fontColor([Colors.ink])
          }
          .width(32)
          .height(32)
          .padding(0)
          .backgroundColor(Colors.control)
          .responseRegion(ButtonStyles.touchRegion(32))
          .accessibilityText(tr('html_card_stop'))
          .bindTips(tr('html_card_stop'))
          .onClick((): void => {
            this.stopExecution();
          })
          .id('assistant.html.stop')
        }
      }
      .width('100%')
      .alignItems(VerticalAlign.Center)

      if (this.isExecuting()) {
        if (!this.expanded) {
          Column() {
            this.sandboxedWeb(this.inlineController, true, this.cardHeight())
          }
          .width('100%')
          .id('assistant.html.web')
        }
      } else {
        Column({ space: Tokens.gap }) {
          if (this.fallbackText()) {
            Text(this.fallbackText())
              .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('secondary'))
              .maxFontScale(Tokens.typeMaxScale('secondary'))
              .fontColor(Colors.secondary)
              .maxLines(this.isExecutionEnabled() ? 4 : 20)
              .textOverflow({ overflow: TextOverflow.Ellipsis })
              .width('100%')
              .id('assistant.html.fallback')
          }
          if (this.isExecutionEnabled()) {
            Button(tr(this.autoRun ? 'html_card_retry' : 'html_card_run'), { buttonStyle: ButtonStyleMode.EMPHASIZED })
              .fontSize(Tokens.typeSize('buttonSecondary', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('buttonSecondary'))
              .maxFontScale(Tokens.typeMaxScale('buttonSecondary'))
              .constraintSize({ minHeight: Tokens.touch })
              .onClick((): void => {
                this.startExecution();
              })
              .id('assistant.html.run')
          }
          Text(tr('html_card_fallback_note'))
            .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('caption'))
            .maxFontScale(Tokens.typeMaxScale('caption'))
            .fontColor(Colors.secondary)
            .width('100%')
        }
        .width('100%')
        .alignItems(HorizontalAlign.Start)
      }
    }
    .width('100%')
    .padding(Tokens.spaceS)
    .backgroundColor(Colors.codeSurface)
    .borderRadius(Tokens.radiusControl)
    .id('assistant.html.card')
    .onVisibleAreaChange([0, 0.25, 1], (visible: boolean, ratio: number): void => {
      this.visibleAreaChanged(visible, ratio);
    })
    .bindContentCover($$this.expanded, this.expandedModal())
  }
}
