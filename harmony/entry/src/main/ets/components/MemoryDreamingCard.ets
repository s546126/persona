import { Colors } from '../design/Colors';
import { PersonaStatusPill } from '../design/NormalizedPrimitives';
import { PhoneStyle } from '../design/PhoneStyle';
import { tr } from '../design/Strings';
import { Tokens } from '../design/Tokens';
import { Haptics } from '../platform/Haptics';
import { NativeEnvironment, nativeEnvironment } from '../platform/NativeEnvironment';

@ComponentV2
export struct MemoryDreamingCard {
  @Param dreamingEnabled: boolean = false;
  @Param saving: boolean = false;
  @Param canWrite: boolean = true;
  @Param errorMessage: string = '';
  @Event onToggle: (next: boolean) => void = (_next: boolean) => {};
  @Local private env: NativeEnvironment = nativeEnvironment;

  build() {
    Column({ space: Tokens.gap }) {
      Column({ space: Tokens.gap }) {
        Row({ space: Tokens.inset }) {
          SymbolGlyph($r('sys.symbol.wand_and_stars'))
            .fontSize('20vp')
            .fontColor([Colors.ai])
            .accessibilityLevel('no')
          Text(tr('memory_dreaming_title'))
            .layoutWeight(1)
            .fontSize(Tokens.typeSize('cardTitle', this.env.isCompactSlab))
            .minFontScale(Tokens.typeMinScale('cardTitle'))
            .maxFontScale(Tokens.typeMaxScale('cardTitle'))
            .lineHeight(Tokens.typeLineHeightVp('cardTitle', this.env.fontScale, this.env.isCompactSlab))
            .fontWeight(FontWeight.Medium)
            .fontColor(Colors.ink)
            .maxLines(2)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
          PersonaStatusPill({
            tone: this.saving ? 'working' : this.dreamingEnabled ? 'ai' : 'neutral',
            label: tr(this.saving ? 'memory_dreaming_status_saving' : this.dreamingEnabled ? 'memory_dreaming_status_on' : 'memory_dreaming_status_off'),
            identity: 'assistant.memory.dreaming.status'
          })
          Toggle({ type: ToggleType.Switch, isOn: this.dreamingEnabled })
            .selectedColor(Colors.positive)
            .enabled(this.canWrite && !this.saving)
            .accessibilityText(tr('memory_dreaming_title'))
            .onChange((value: boolean) => {
              if (value !== this.dreamingEnabled) {
                Haptics.selection();
                this.onToggle(value);
              }
            })
            .id('assistant.memory.dreaming')
        }
        .width('100%')
        .constraintSize({ minHeight: Tokens.touch })

        Text(tr('memory_dreaming_hint'))
          .fontSize(Tokens.typeSize('secondary', this.env.isCompactSlab))
          .minFontScale(Tokens.typeMinScale('secondary'))
          .maxFontScale(Tokens.typeMaxScale('secondary'))
          .lineHeight(Tokens.typeLineHeightVp('secondary', this.env.fontScale, this.env.isCompactSlab))
          .fontColor(Colors.secondary)
          .width('100%')

        if (this.errorMessage) {
          Row({ space: Tokens.spaceS }) {
            SymbolGlyph($r('sys.symbol.exclamationmark_circle'))
              .fontSize('15vp')
              .fontColor([Colors.danger])
              .accessibilityLevel('no')
            Text(this.errorMessage)
              .layoutWeight(1)
              .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
              .minFontScale(Tokens.typeMinScale('caption'))
              .maxFontScale(Tokens.typeMaxScale('caption'))
              .lineHeight(Tokens.typeLineHeightVp('caption', this.env.fontScale, this.env.isCompactSlab))
              .fontColor(Colors.danger)
          }
          .width('100%')
          .padding({ left: Tokens.spaceM, right: Tokens.spaceM, top: Tokens.spaceS, bottom: Tokens.spaceS })
          .backgroundColor(Colors.dangerWash)
          .borderRadius(Tokens.radiusControl)
          .id('assistant.memory.dreaming.error')
        }
      }
      .width('100%')
      .alignItems(HorizontalAlign.Start)
      .padding(Tokens.spaceL)
      .backgroundColor(Colors.surface)
      .borderRadius(PhoneStyle.cardRadius)
      .border({ width: PhoneStyle.surfaceEdgeWidth(0.5), color: PhoneStyle.cardBorder(this.env.dark), radius: PhoneStyle.cardRadius })
      .shadow(PhoneStyle.cardElevation(this.env.dark))

      Text(tr('memory_dreaming_footer'))
        .fontSize(Tokens.typeSize('caption', this.env.isCompactSlab))
        .minFontScale(Tokens.typeMinScale('caption'))
        .maxFontScale(Tokens.typeMaxScale('caption'))
        .lineHeight(Tokens.typeLineHeightVp('caption', this.env.fontScale, this.env.isCompactSlab))
        .fontColor(Colors.secondary)
        .padding({ left: Tokens.spaceXs, right: Tokens.spaceXs })
        .width('100%')
        .id('assistant.memory.dreaming.footer')
    }
    .width('100%')
    .alignItems(HorizontalAlign.Start)
  }
}
