import { ElButton } from 'element-plus/es/components/button/index'
import { ElCol } from 'element-plus/es/components/col/index'
import { ElRow } from 'element-plus/es/components/row/index'
import { ElCollapse, ElCollapseItem } from 'element-plus/es/components/collapse/index'
import { ElDialog } from 'element-plus/es/components/dialog/index'
import { ElForm, ElFormItem } from 'element-plus/es/components/form/index'
import { ElIcon } from 'element-plus/es/components/icon/index'
import { ElInput } from 'element-plus/es/components/input/index'
import { ElSelect, ElOption } from 'element-plus/es/components/select/index'
import { ElSwitch } from 'element-plus/es/components/switch/index'
import { ElTooltip } from 'element-plus/es/components/tooltip/index'

export function installEditorComponents(app) {
  for (const component of [ElButton, ElCol, ElRow, ElCollapse, ElCollapseItem,
    ElDialog, ElForm, ElFormItem, ElIcon, ElInput, ElSelect, ElOption, ElSwitch, ElTooltip]) {
    app.component(component.name, component)
  }
}
