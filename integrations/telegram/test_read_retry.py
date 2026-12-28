import io
import unittest
from unittest.mock import AsyncMock, patch
from telethon.errors import RpcCallFailError
from telethon.tl.functions.messages import GetDialogsRequest
import connector


class Retry(unittest.IsolatedAsyncioTestCase):
    async def test_scan_recovers(self):
        scan = AsyncMock(side_effect=[RpcCallFailError(object.__new__(GetDialogsRequest))] * 2 + [None])
        with patch('asyncio.sleep', new_callable=AsyncMock) as sleep, patch('sys.stderr', new_callable=io.StringIO) as log:
            bridge = object.__new__(connector.Connector)
            bridge.client = AsyncMock()
            async def dialogs():
                await scan()
                if False:
                    yield None
            bridge.client.iter_dialogs = dialogs
            await bridge.backfill(10)
            self.assertEqual([c.args[0] for c in sleep.await_args_list], [2, 4])
            self.assertIn('GetDialogsRequest', log.getvalue())
            self.assertEqual(scan.await_count, 3)

    async def test_bounded_and_safe(self):
        read = AsyncMock(side_effect=RpcCallFailError('private-value'))
        with patch('asyncio.sleep', new_callable=AsyncMock) as sleep, patch('sys.stderr', new_callable=io.StringIO) as log:
            with self.assertRaises(RpcCallFailError):
                await connector.retry_read('backfill', read)
            self.assertNotIn('private-value', log.getvalue())
            self.assertEqual([c.args[0] for c in sleep.await_args_list], [2, 4, 8, 16, 32, 60])
            self.assertEqual(read.await_count, 7)
            invalid = AsyncMock(side_effect=ValueError('invalid'))
            with self.assertRaises(ValueError):
                await connector.retry_read('backfill', invalid)
            invalid.assert_awaited_once()

    async def test_identity_does_not_misclassify_server_error_as_logged_out(self):
        client = AsyncMock()
        client.is_user_authorized.return_value = False
        client.get_me.side_effect = [RpcCallFailError(None), 'account']
        with patch('asyncio.sleep', new_callable=AsyncMock), patch('sys.stderr', new_callable=io.StringIO):
            self.assertEqual(await connector.identity(client), 'account')
            client.get_me.side_effect = [None]
            with self.assertRaisesRegex(ValueError, 'login required'):
                await connector.identity(client)
