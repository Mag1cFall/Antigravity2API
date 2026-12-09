import { Code, KeyRound, Link2, Play, Sparkles } from 'lucide-react'

import { Card, CardBody, CardHeader } from '@/components/ui/card'
import { PageHeader } from '@/components/ui/page'
import { AddKeyButton, ApiKeyList, useApiKeys } from '@/features/connect/ApiKeys'
import { CapabilityList } from '@/features/connect/CapabilityList'
import { ClientConfigs } from '@/features/connect/ClientConfigs'
import { ConnectionTest } from '@/features/connect/ConnectionTest'
import { EndpointList } from '@/features/connect/EndpointList'
import { codeText, useMessages } from '@/lib/i18n'

// KeysCard 是 API key 的生成与管理，标题行的添加按钮在读到设置前已占位并禁用，没有 key 时改由列表中的按钮添加
function KeysCard() {
  const m = useMessages('connect')
  const { settings, keys } = useApiKeys()
  return (
    <Card>
      <CardHeader
        icon={<KeyRound size={16} aria-hidden />}
        title={m.keys}
        description={codeText(m.keysHint)}
        actions={(!settings.data || keys.length > 0) && <AddKeyButton />}
      />
      <CardBody>
        <ApiKeyList />
      </CardBody>
    </Card>
  )
}

// ConnectPage 是接入页：三种协议的接口地址、API key 管理、按用途列出的能力与示例和各客户端的现成配置
export function ConnectPage() {
  const m = useMessages('connect')
  return (
    <>
      <PageHeader title={m.title} />
      <div className="grid grid-cols-1 items-start gap-4 xl:grid-cols-2">
        <Card>
          <CardHeader
            icon={<Link2 size={16} aria-hidden />}
            title={m.endpoints}
            description={m.endpointsHint}
          />
          <CardBody>
            <EndpointList />
          </CardBody>
        </Card>
        <KeysCard />
      </div>
      <Card>
        <CardHeader
          icon={<Play size={16} aria-hidden />}
          title={m.testTitle}
          description={m.testDescription}
        />
        <CardBody>
          <ConnectionTest />
        </CardBody>
      </Card>
      <Card>
        <CardHeader
          icon={<Sparkles size={16} aria-hidden />}
          title={m.capabilities}
          description={m.capabilitiesHint}
        />
        <CardBody>
          <CapabilityList />
        </CardBody>
      </Card>
      <Card>
        <CardHeader
          icon={<Code size={16} aria-hidden />}
          title={m.clients}
          description={m.clientsHint}
        />
        <CardBody>
          <ClientConfigs />
        </CardBody>
      </Card>
    </>
  )
}
